package main

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"io"
	"math/bits"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
)

// Compose only publishes this listener on host loopback. NAT can replace the
// socket peer with the kernel bridge gateway, never authorize its entire CIDR.
func hostLoopbackPublication(next http.Handler, peers []netip.Addr) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, err := netip.ParseAddrPort(r.RemoteAddr)
		ip := peer.Addr().Unmap().WithZone("")
		if err != nil || !ip.IsValid() || !(ip.IsLoopback() || slices.Contains(peers, ip)) {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func localAgreementPublishedPeers() []netip.Addr {
	var peers []netip.Addr
	for path, parse := range map[string]func(io.Reader) netip.Addr{
		"/proc/net/route":      localAgreementBridgePeer,
		"/proc/net/ipv6_route": localAgreementIPv6BridgePeer,
	} {
		if file, err := os.Open(path); err == nil {
			ip := parse(file)
			_ = file.Close()
			if ip.IsValid() {
				peers = append(peers, ip)
			}
		}
	}
	return peers
}

// The kernel route table stores IPv6 addresses in network byte order.
func localAgreementIPv6BridgePeer(r io.Reader) netip.Addr {
	var gateway netip.Addr
	scan := bufio.NewScanner(r)
	for scan.Scan() {
		f := strings.Fields(scan.Text())
		if len(f) != 10 || f[9] == "lo" || f[0] != strings.Repeat("0", 32) || f[1] != "00" {
			continue
		}
		flags, err := strconv.ParseUint(f[8], 16, 32)
		if err != nil || flags&3 != 3 || flags&0x200 != 0 {
			continue
		}
		raw, err := hex.DecodeString(f[4])
		ip, ok := netip.AddrFromSlice(raw)
		if gateway.IsValid() || err != nil || !ok || !ip.Is6() || ip.Is4In6() || !(ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
			return netip.Addr{}
		}
		gateway = ip
	}
	if scan.Err() != nil {
		return netip.Addr{}
	}
	return gateway
}

func localAgreementBridgePeer(r io.Reader) netip.Addr {
	type connectedRoute struct {
		device string
		prefix netip.Prefix
	}
	var connected []connectedRoute
	var gateway netip.Addr
	var device string
	parser := bufio.NewScanner(r)
	for parser.Scan() {
		f := strings.Fields(parser.Text())
		if len(f) < 8 || f[0] == "lo" {
			continue
		}
		flags, err := strconv.ParseUint(f[3], 16, 32)
		if err != nil || flags&1 == 0 || flags&0x200 != 0 { // RTF_UP, not RTF_REJECT.
			continue
		}
		dst, next, mask := routeIPv4(f[1]), routeIPv4(f[2]), routeIPv4(f[7])
		if !dst.IsValid() || !mask.IsValid() {
			continue
		}
		if dst.IsUnspecified() && mask.IsUnspecified() && flags&2 != 0 { // RTF_GATEWAY.
			if gateway.IsValid() || !next.IsPrivate() {
				return netip.Addr{}
			}
			gateway, device = next, f[0]
		} else if flags&2 == 0 && next.IsUnspecified() {
			binaryMask := binary.BigEndian.Uint32(mask.AsSlice())
			n := bits.OnesCount32(binaryMask)
			if n > 0 && binaryMask == ^uint32(0)<<(32-n) {
				connected = append(connected, connectedRoute{f[0], netip.PrefixFrom(dst, n).Masked()})
			}
		}
	}
	if parser.Err() == nil && gateway.IsValid() {
		for _, route := range connected {
			if route.device == device && route.prefix.Contains(gateway) {
				return gateway
			}
		}
	}
	return netip.Addr{}
}

func routeIPv4(raw string) netip.Addr {
	n, err := strconv.ParseUint(raw, 16, 32)
	if err != nil || len(raw) != 8 {
		return netip.Addr{}
	}
	// /proc/net/route renders the kernel's IPv4 word in native byte order.
	var octets [4]byte
	binary.NativeEndian.PutUint32(octets[:], uint32(n))
	return netip.AddrFrom4(octets)
}
