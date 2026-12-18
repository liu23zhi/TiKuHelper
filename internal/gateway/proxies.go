package gateway

import (
	"fmt"
	"net/netip"
	"strings"

	"github.com/itihey/tikuAdapter/internal/proxysource"
)

func ProxyConfig(raw string) (string, error) {
	explicit, err := proxysource.Normalize([]string{raw})
	if err != nil {
		return "", err
	}
	return renderProxyConfig(proxysource.ClientRanges(explicit), explicit), nil
}

// Until a successful database read there is no policy. In particular, a
// missing table is not the administrator choosing an empty list.
func StrictProxyConfig() string { return renderProxyConfig(nil, nil) }

func renderProxyConfig(client, explicit []string) string {
	var b strings.Builder
	for _, entry := range client {
		fmt.Fprintf(&b, "set_real_ip_from %s;\n", entry)
	}
	b.WriteString("real_ip_header X-Forwarded-For;\nreal_ip_recursive on;\ngeo $realip_remote_addr $tiku_trusted_proto {\n default 0;\n")
	for _, entry := range explicit {
		if addr, e := netip.ParseAddr(entry); e == nil {
			entry = netip.PrefixFrom(addr, addr.BitLen()).String()
		}
		fmt.Fprintf(&b, " %s 1;\n", entry)
	}
	b.WriteString("}\nmap \"$scheme:$tiku_trusted_proto:$http_x_forwarded_proto\" $tiku_forwarded_proto {\n default $scheme;\n ~*^http:1:https$ https;\n}\n")
	return b.String()
}
