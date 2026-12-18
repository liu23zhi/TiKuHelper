package search

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	pkgerrors "github.com/itihey/tikuAdapter/pkg/errors"
	"github.com/itihey/tikuAdapter/pkg/model"
	"github.com/tidwall/gjson"
	"golang.org/x/net/http/httpguts"
)

// Requests are rendered only into parsed values. No script, URL authority,
// header name or response expression is supplied by the caller or the model.
type KV struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}
type API struct {
	URL       string `json:"url"`
	Method    string `json:"method"`
	Headers   []KV   `json:"headers"`
	Query     []KV   `json:"query,omitempty"`
	Body      string `json:"body"`
	Answer    string `json:"answer"`
	Separator string `json:"separator"`
}

const customResponseLimit = 1 << 20

var errChannelDestination = noChargeFailure(errors.New("题库地址不允许访问"))

func (in API) Validate() (string, error) {
	u, err := url.Parse(in.URL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") ||
		strings.ContainsAny(u.Host, "{}$%\\") || len(u.Host) > 480 || strings.HasSuffix(u.Host, ":") {
		return "", errors.New("需使用固定的 HTTP 或 HTTPS 主机和端口，不能包含用户信息或片段")
	}
	if port := u.Port(); port != "" {
		n, e := strconv.ParseUint(port, 10, 16)
		if e != nil || n == 0 {
			return "", errChannelDestination
		}
		if (n == 80 && u.Scheme == "http") || (n == 443 && u.Scheme == "https") {
			u.Host = strings.TrimSuffix(u.Host, ":"+port)
		} else if strconv.Itoa(int(n)) != port {
			return "", errChannelDestination
		}
	}
	if _, err := url.ParseQuery(u.RawQuery); err != nil {
		return "", errors.New("查询参数格式无效")
	}
	if in.Method != "GET" && in.Method != "POST" {
		return "", errors.New("请求方法只能选择 GET 或 POST")
	}
	if strings.TrimSpace(in.Answer) == "" || len(in.Answer) > 512 || strings.Contains(in.Answer, "@") {
		return "", errors.New("需填写 GJSON 答案路径，不支持修饰器")
	}
	for _, h := range in.Headers {
		key := http.CanonicalHeaderKey(h.Key)
		if !httpguts.ValidHeaderFieldName(key) || !httpguts.ValidHeaderFieldValue(h.Value) || strings.Contains(h.Key, "$") {
			return "", errors.New("请求头格式无效")
		}
		switch key {
		case "Host", "Content-Length", "Connection", "Upgrade", "Transfer-Encoding", "Proxy-Authorization", "Proxy-Connection":
			return "", errors.New("不允许设置连接或代理请求头")
		}
	}
	if _, err := in.render(model.SearchRequest{Question: "测试题", Options: []string{"A", "B"}}); err != nil {
		return "", err
	}
	return strings.ToLower(u.Scheme + "://" + u.Host), nil
}

func channelAddressAllowed(ip netip.Addr, port uint16, confirmed bool) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.Zone() != "" || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() ||
		ip == netip.MustParseAddr("168.63.129.16") || ip == netip.MustParseAddr("fd00:ec2::254") ||
		ip == netip.MustParseAddr("fd20:ce::254") || ip == netip.MustParseAddr("192.0.0.192") ||
		netip.MustParsePrefix("100.64.0.0/10").Contains(ip) || netip.MustParsePrefix("64:ff9b::/96").Contains(ip) ||
		netip.MustParsePrefix("0.0.0.0/8").Contains(ip) || netip.MustParsePrefix("240.0.0.0/4").Contains(ip) {
		return false
	}
	if ip.IsPrivate() || ip.IsLoopback() {
		switch port {
		case 8060, 8061, 8680, 9043, 9200, 9300:
			return false
		}
		return confirmed
	}
	return ip.IsGlobalUnicast()
}

func channelHTTPClient(confirmed bool) *http.Client {
	dialer := &net.Dialer{Timeout: 3 * time.Second, Control: func(_, addr string, _ syscall.RawConn) error {
		target, err := netip.ParseAddrPort(addr)
		if err != nil || !channelAddressAllowed(target.Addr(), target.Port(), confirmed) {
			return errChannelDestination
		}
		return nil
	}}
	return &http.Client{Timeout: 5 * time.Second,
		Transport:     &http.Transport{DialContext: dialer.DialContext, DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func expandChannelValues(raw string, req model.SearchRequest, escape func(string) string) string {
	options, _ := json.Marshal(append([]string{}, req.Options...))
	return strings.NewReplacer("${question}", escape(req.Question), "${options}", escape(string(options)),
		"${type}", strconv.Itoa(req.Type), "${courseName}", escape(req.CourseName)).Replace(raw)
}

func renderChannelJSON(v any, req model.SearchRequest) any {
	switch t := v.(type) {
	case string:
		if t == "${options}" {
			return append([]string{}, req.Options...)
		}
		if t == "${type}" {
			return req.Type
		}
		return expandChannelValues(t, req, func(v string) string { return v })
	case []any:
		for i, item := range t {
			t[i] = renderChannelJSON(item, req)
		}
	case map[string]any:
		for k, item := range t {
			t[k] = renderChannelJSON(item, req)
		}
	}
	return v
}

func (in API) render(req model.SearchRequest) (*http.Request, error) {
	u, err := url.Parse(in.URL)
	if err != nil {
		return nil, errChannelDestination
	}
	unescaped := func(v string) string { return v }
	raw := strings.SplitN(in.URL, "?", 2)[0]
	// Path components and query values have different encoding rules.
	destination := expandChannelValues(raw, req, url.PathEscape)
	values, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return nil, errChannelDestination
	}
	for key, vals := range values {
		for i, v := range vals {
			values[key][i] = expandChannelValues(v, req, unescaped)
		}
	}
	for _, kv := range in.Query {
		values.Add(kv.Key, expandChannelValues(kv.Value, req, unescaped))
	}
	if len(values) > 0 {
		destination += "?" + values.Encode()
	}
	headers := http.Header{}
	for _, kv := range in.Headers {
		value := expandChannelValues(kv.Value, req, unescaped)
		if !httpguts.ValidHeaderFieldValue(value) {
			return nil, errors.New("请求头包含非法字符")
		}
		headers.Set(kv.Key, value)
	}
	var body []byte
	if in.Method == "POST" && in.Body != "" {
		format := strings.ToLower(strings.TrimSpace(strings.Split(headers.Get("Content-Type"), ";")[0]))
		if format == "" {
			format = "application/x-www-form-urlencoded"
			if strings.HasPrefix(strings.TrimSpace(in.Body), "{") || strings.HasPrefix(strings.TrimSpace(in.Body), "[") {
				format = "application/json"
			}
			headers.Set("Content-Type", format)
		}
		switch format {
		case "application/json":
			var value any
			// Legacy configurations also used an unquoted numeric ${type}.
			// Only substitute this known integer before parsing. Text and list
			// values are still rendered into decoded fields, never into raw JSON.
			rawBody := in.Body
			if !json.Valid([]byte(rawBody)) {
				rawBody = strings.ReplaceAll(rawBody, "${type}", strconv.Itoa(req.Type))
			}
			decoder := json.NewDecoder(strings.NewReader(rawBody))
			decoder.UseNumber()
			if !json.Valid([]byte(rawBody)) || decoder.Decode(&value) != nil {
				return nil, errors.New("JSON 正文格式错误，请将模板变量放在双引号中")
			}
			body, err = json.Marshal(renderChannelJSON(value, req))
			if err != nil {
				return nil, errors.New("JSON 正文无法编码")
			}
		case "application/x-www-form-urlencoded":
			form, e := url.ParseQuery(in.Body)
			if e != nil {
				return nil, errors.New("表单正文格式错误")
			}
			for key, vals := range form {
				for i, v := range vals {
					form[key][i] = expandChannelValues(v, req, unescaped)
				}
			}
			body = []byte(form.Encode())
		default:
			return nil, errors.New("请求正文只支持 JSON 或表单")
		}
	}
	ctx := req.RequestContext
	if ctx == nil {
		ctx = context.Background()
	}
	r, err := http.NewRequestWithContext(ctx, in.Method, destination, bytes.NewReader(body))
	if err != nil || !strings.EqualFold(r.URL.Host, u.Host) || r.URL.Scheme != u.Scheme {
		return nil, errChannelDestination
	}
	r.Header = headers
	return r, nil
}

func (in API) ValidateRequest(req model.SearchRequest) error {
	if _, err := in.Validate(); err != nil {
		return errChannelDestination
	}
	_, err := in.render(req)
	return err
}

func (in API) Search(req model.SearchRequest, confirmedOrigin string) ([][]string, error) {
	origin, err := in.Validate()
	if err != nil {
		return nil, errChannelDestination
	}
	request, err := in.render(req)
	if err != nil {
		return nil, noChargeFailure(err)
	}
	res, err := channelHTTPClient(origin == confirmedOrigin).Do(request)
	if err != nil {
		if errors.Is(err, errChannelDestination) {
			return nil, errChannelDestination
		}
		return nil, pkgerrors.ErrTargetServerError
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusTooManyRequests {
		return nil, pkgerrors.ErrTargetAPIFlow
	}
	if rejectedWithoutExecution(res.StatusCode) {
		return nil, noChargeFailure(pkgerrors.ErrTargetServerError)
	}
	if res.StatusCode/100 != 2 {
		return nil, pkgerrors.ErrTargetServerError
	}
	payload, err := io.ReadAll(io.LimitReader(res.Body, customResponseLimit+1))
	if err != nil || len(payload) > customResponseLimit || !gjson.ValidBytes(payload) {
		return nil, pkgerrors.ErrParserJSON
	}
	value := gjson.GetBytes(payload, in.Answer)
	if !value.Exists() || value.Type == gjson.Null {
		return nil, pkgerrors.ErrTargetNoAnswer
	}
	if value.IsArray() {
		group := []string{}
		for _, v := range value.Array() {
			if v.IsObject() || v.IsArray() || v.Type == gjson.Null {
				return nil, pkgerrors.ErrParserJSON
			}
			group = append(group, v.String())
		}
		if len(group) == 0 {
			return nil, pkgerrors.ErrTargetNoAnswer
		}
		return [][]string{group}, nil
	}
	if value.IsObject() {
		return nil, pkgerrors.ErrParserJSON
	}
	sep := in.Separator
	if sep == "" {
		sep = "#"
	}
	return [][]string{strings.Split(value.String(), sep)}, nil
}
