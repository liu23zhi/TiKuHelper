package proxysource

import (
	"reflect"
	"testing"
)

func TestS04StrictTrustedProxyPolicy(t *testing.T) {
	trustAll := []string{}
	for _, tc := range []struct {
		name, mode, value string
		want              []string
		bad               bool
	}{
		// ① 空 / none → 信任所有（不再拒绝启动）
		{"missing", "production", "", trustAll, false},
		{"whitespace", "production", "  ", trustAll, false},
		{"none", "production", " none ", trustAll, false},
		{"dev_missing", "development", "", trustAll, false},
		{"dev_none", "development", "none", trustAll, false},
		// ② 具体条目 → 规范化（局域网段由 ClientRanges 补，这里不补）
		{"restricted", "production", "127.0.0.1, 10.1.0.0/16, 2001:db8::/32", []string{"127.0.0.1", "10.1.0.0/16", "2001:db8::/32"}, false},
		{"public_ip", "production", "8.8.8.8", []string{"8.8.8.8"}, false},
		{"mapped_ip", "production", "::ffff:127.0.0.1", []string{"127.0.0.1"}, false},
		// ③ 无效 → 报错
		{"invalid", "production", "garbage", nil, true},
		{"empty_entry", "production", "127.0.0.1,", nil, true},
		{"mixed_none", "production", "none,127.0.0.1", nil, true},
		{"all4", "production", "0.0.0.0/0", nil, true}, {"all6", "production", "::/0", nil, true},
		{"split_all4", "production", "0.0.0.0/1,128.0.0.0/1", nil, true},
		{"split_all6", "production", "::/1,8000::/1", nil, true},
		{"mapped_all4", "production", "::ffff:0.0.0.0/96", nil, true},
		{"mapped_split_all4", "production", "::ffff:0.0.0.0/97,::ffff:128.0.0.0/97", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Normalize([]string{tc.value})
			if (err != nil) != tc.bad || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got=%v err=%v want=%v bad=%v", got, err, tc.want, tc.bad)
			}
		})
	}
}
