package proxysource

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"
)

// 语义以 task_doc/67-TRUSTED_PROXIES语义定义.md 为准：
//
//	空 或 none       → 信任所有（0.0.0.0/0 + ::/0）
//	具体 IP/CIDR     → 用户条目 + 前置「局域网/本地」默认段
//	写了但解析不出   → 报错
func TestIntegrationStrictProxyPolicy(t *testing.T) {
	// withLocal 是「用户条目 + 局域网默认段」的期望值。
	withLocal := func(entries ...string) []string {
		out := append([]string{}, entries...)
		return append(out, defaultTrustedProxies...)
	}
	cases := []struct {
		name, raw string
		want      []string
		fail      bool
	}{
		// ① 空 / none → 信任所有（不再报错）
		{name: "missing", want: []string{trustAllProxiesIPv4, trustAllProxiesIPv6}},
		{name: "none", raw: "none", want: []string{trustAllProxiesIPv4, trustAllProxiesIPv6}},
		{name: "none_with_spaces", raw: "  none  ", want: []string{trustAllProxiesIPv4, trustAllProxiesIPv6}},
		// ② 具体条目 → 条目 + 局域网默认段
		{name: "exact_ip", raw: "192.0.2.9", want: withLocal("192.0.2.9")},
		{name: "netmask", raw: "192.0.2.0/255.255.255.0", want: withLocal("192.0.2.0/24")},
		{name: "rich_list", raw: "trusted_proxies: [192.0.2.9, 198.51.100.0/24]", want: withLocal("192.0.2.9", "198.51.100.0/24")},
		// ③ 写了但无效 → 报错
		{name: "partial_invalid", raw: "192.0.2.9,not-an-ip", fail: true}, {name: "wildcard", raw: "*", fail: true},
		{name: "whole_v4", raw: "0.0.0.0/0", fail: true}, {name: "whole_v6", raw: "::/0", fail: true},
		{name: "whole_v4_union", raw: "0.0.0.0/1,128.0.0.0/1", fail: true},
		{name: "mapped_whole_v4", raw: "::ffff:0.0.0.0/96", fail: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			values, err := Normalize([]string{c.raw})
			if (err != nil) != c.fail {
				t.Fatalf("expected failure=%v got=%v", c.fail, err)
			}
			if !c.fail && !reflect.DeepEqual(ClientRanges(values), c.want) {
				t.Fatalf("list changed: got %v want %v", ClientRanges(values), c.want)
			}
		})
	}
}

func TestIntegrationProxyRangeChild(t *testing.T) {
	raw := os.Getenv("QA_PROXY_RANGE")
	if raw == "" {
		t.Skip("subprocess helper")
	}
	values, invalid := parseTrustedProxyEntries(raw)
	b, _ := json.Marshal(struct {
		Entries []string
		Invalid []string
	}{values, invalid})
	os.Stdout.Write(append([]byte("QA_RANGE="), append(b, '\n')...))
}
func TestIntegrationProxyUpperRangeTerminates(t *testing.T) {
	for _, raw := range []string{"0.0.0.0-255.255.255.255", "255.255.255.254-255.255.255.255"} {
		t.Run(raw, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			c := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestIntegrationProxyRangeChild$")
			c.Env = append(os.Environ(), "QA_PROXY_RANGE="+raw)
			out, e := c.CombinedOutput()
			if ctx.Err() != nil {
				t.Fatal("IPv4 upper-bound range parser failed to terminate")
			}
			if e != nil || !strings.Contains(string(out), "QA_RANGE=") {
				t.Fatalf("child failed %v %s", e, out)
			}
		})
	}
}
