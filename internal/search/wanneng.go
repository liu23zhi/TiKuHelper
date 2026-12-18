package search

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/go-resty/resty/v2"
	"github.com/itihey/tikuAdapter/pkg/errors"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"github.com/itihey/tikuAdapter/pkg/model"
)

type result struct {
	Group   string        `json:"group"`
	Num     int           `json:"num"`
	Answers []interface{} `json:"answers"`
	Success bool          `json:"success"`
}

type wapiResponse struct {
	Timestamp int64  `json:"timestamp"`
	Code      int    `json:"code"`
	Message   string `json:"message"`
	Result    result `json:"result"`
}

// WannengClient icodef题库
type WannengClient struct {
	Enable bool
	Token  string
}

// getHTTPClient 获取HTTP客户端
func (in *WannengClient) getHTTPClient() *resty.Client {
	return resty.New().
		SetTimeout(5*time.Second).
		SetRetryCount(1).
		SetRetryWaitTime(1*time.Second).
		AddRetryCondition(func(r *resty.Response, err error) bool {
			return err == nil && r != nil && strings.Contains(r.String(), "已限流,正在重新请求...")
		}).
		SetRetryMaxWaitTime(10*time.Second).
		AddRetryHook(func(r *resty.Response, err error) {
			logger.SysError(fmt.Sprintf("万能题库触发流控限制，状态码 %d，正在重试", r.StatusCode()))
		}).
		SetHeader("Content-Type", "application/json")
}

// SearchAnswer 搜索答案
func (in *WannengClient) SearchAnswer(req model.SearchRequest) (answer [][]string, err error) {
	answer = make([][]string, 0)
	if !in.Enable {
		return answer, nil
	}

	url := "http://lyck6.cn/scriptService/api/autoFreeAnswer"
	if in.Token != "" && len(in.Token) == 10 {
		url = "http://lyck6.cn/scriptService/api/autoAnswer/" + in.Token
	}
	// plat 已从 SearchRequest 移除（历史取值恒为 -1），因此不再向上游发送该头。
	resp, err := channelRequest(in.getHTTPClient(), req).
		SetBody(req).
		Post(url)
	if err != nil || resp.StatusCode() != 200 {
		return nil, channelHTTPFailure(resp)
	}

	var res wapiResponse
	err = json.Unmarshal(resp.Body(), &res)
	if err != nil {
		return nil, errors.ErrTargetServerError
	}
	// 不等于0就是请求失败
	if !res.Result.Success || res.Code != 0 {
		if err := channelBusinessFailure(res.Code, res.Message); err != nil {
			return nil, err
		}
	}
	if res.Code != 0 {
		return nil, errors.ErrTargetServerError
	}
	if res.Result.Success {
		var as []string
		for _, v := range res.Result.Answers {
			switch val := v.(type) {
			case float64:
				if val < 0 || val >= float64(len(req.Options)) || val != float64(int(val)) {
					return nil, errors.ErrParserJSON
				}
				as = append(as, req.Options[int(val)])
			case int:
				if val < 0 || val >= len(req.Options) {
					return nil, errors.ErrParserJSON
				}
				as = append(as, req.Options[val])
			case string:
				as = append(as, val)
			default:
				return nil, errors.ErrParserJSON
			}
		}
		return [][]string{as}, nil
	}
	return answer, nil
}
