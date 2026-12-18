package proxysource

import (
	"reflect"
	"testing"
)

// 多种写法必须都能解析出来。
func TestParseTrustedProxyEntriesFormats(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want []string
	}{
		{name: "one per line", raw: "172.26.0.3\n10.0.0.0/8\n", want: []string{"172.26.0.3", "10.0.0.0/8"}},
		{name: "comma separated", raw: "172.26.0.3, 172.18.0.0/16", want: []string{"172.26.0.3", "172.18.0.0/16"}},
		{name: "semicolon separated", raw: "172.26.0.3;10.0.0.0/8;", want: []string{"172.26.0.3", "10.0.0.0/8"}},
		{name: "crlf and bom", raw: "\ufeff172.26.0.3\r\n10.0.0.0/8\r\n", want: []string{"172.26.0.3", "10.0.0.0/8"}},
		{name: "hash comment", raw: "# 反代\n172.26.0.3 # 说明\n", want: []string{"172.26.0.3"}},
		{name: "slash comment", raw: "// 反代\n172.26.0.3\n", want: []string{"172.26.0.3"}},
		{name: "yaml list", raw: "- 172.26.0.3\n- 10.0.0.0/8\n", want: []string{"172.26.0.3", "10.0.0.0/8"}},
		{name: "json array", raw: `["172.26.0.3", "10.0.0.0/8"]`, want: []string{"172.26.0.3", "10.0.0.0/8"}},
		{name: "key value", raw: "trusted_proxies: 172.26.0.3, 10.0.0.0/8", want: []string{"172.26.0.3", "10.0.0.0/8"}},
		{name: "yaml key with array", raw: "trustedProxies: [172.26.0.3, 10.0.0.0/8]", want: []string{"172.26.0.3", "10.0.0.0/8"}},
		{name: "nginx directive", raw: "set_real_ip_from 172.26.0.3;\nallow 10.0.0.0/8;", want: []string{"172.26.0.3", "10.0.0.0/8"}},
		{name: "entry with label", raw: "172.26.0.3 反向代理容器\n10.0.0.0/8 internal", want: []string{"172.26.0.3", "10.0.0.0/8"}},
		{name: "quoted", raw: "\"172.26.0.3\"\n'10.0.0.0/8'\n", want: []string{"172.26.0.3", "10.0.0.0/8"}},
		{name: "ipv6", raw: "::1\nfd00::/8\n[2001:db8::1]\n", want: []string{"::1", "fd00::/8", "2001:db8::1"}},
		{name: "netmask form", raw: "10.0.0.0/255.0.0.0", want: []string{"10.0.0.0/8"}},
		{name: "range", raw: "172.26.0.10-172.26.0.12", want: []string{"172.26.0.10/31", "172.26.0.12/32"}},
		{name: "range aligned to network", raw: "172.26.0.0-172.26.0.255", want: []string{"172.26.0.0/24"}},
		{name: "dedup", raw: "172.26.0.3\n172.26.0.3\n", want: []string{"172.26.0.3"}},
		{name: "empty", raw: "  \n# 只有注释\n", want: []string{}},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			got, invalid := parseTrustedProxyEntries(testCase.raw)
			if len(invalid) != 0 {
				t.Fatalf("unexpected invalid entries: %v", invalid)
			}
			if len(got) == 0 && len(testCase.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, testCase.want) {
				t.Fatalf("parse = %v, want %v", got, testCase.want)
			}
		})
	}
}

// 信任所有来源的几种写法都要展开成全信任列表。
func TestParseTrustedProxyEntriesTrustAllKeywords(t *testing.T) {
	for _, raw := range []string{"*", "any", "all", "0.0.0.0/0", "::/0"} {
		got, invalid := parseTrustedProxyEntries(raw)
		if len(invalid) != 0 {
			t.Fatalf("%q: unexpected invalid entries: %v", raw, invalid)
		}
		if len(got) == 0 {
			t.Fatalf("%q: expected entries", raw)
		}
	}
	got, _ := parseTrustedProxyEntries("*")
	if !reflect.DeepEqual(got, []string{trustAllProxiesIPv4, trustAllProxiesIPv6}) {
		t.Fatalf("wildcard should expand to trust-all list, got %v", got)
	}
}

// 写错的条目必须被报出来，而不是被当成有效配置或悄悄丢掉。
func TestParseTrustedProxyEntriesReportsInvalid(t *testing.T) {
	got, invalid := parseTrustedProxyEntries("172.26.0.3\n172.26.0.300\n反代容器\n")
	if !reflect.DeepEqual(got, []string{"172.26.0.3"}) {
		t.Fatalf("unexpected entries: %v", got)
	}
	if !reflect.DeepEqual(invalid, []string{"172.26.0.300", "反代容器"}) {
		t.Fatalf("unexpected invalid: %v", invalid)
	}
}
