package main

import (
	"bufio"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"math/bits"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

func newLocalAgreementProof() (string, error) {
	var proof [32]byte
	if _, err := rand.Read(proof[:]); err != nil {
		return "", fmt.Errorf("generate local agreement attestation: %w", err)
	}
	return hex.EncodeToString(proof[:]), nil
}

// Docker can deliver connections to a host-loopback publication via the bridge
// gateway peer. Accept that exact kernel route only when the deployment opts in
// by promising 8060 is published exclusively on host loopback.
func localAgreementPublishedPeer() netip.Addr {
	if os.Getenv("TIKU_LOCAL_AGREEMENT_PUBLISHED") != "1" {
		return netip.Addr{}
	}
	r, err := os.Open("/proc/net/route")
	if err != nil {
		return netip.Addr{}
	}
	defer r.Close()
	return localAgreementBridgePeer(r)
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
