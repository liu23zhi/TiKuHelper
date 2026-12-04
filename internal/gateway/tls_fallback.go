package gateway

import (
	"sort"
	"strings"

	"golang.org/x/net/publicsuffix"
)

type certificateSuffixRoute struct {
	suffix string
	pair   Certificate
}

// nearestCertificateRoutes chooses the longest common DNS suffix for an SNI
// that doesn't match a SAN, without grouping unrelated registrable domains
// merely because they share a public suffix (such as com or co.uk).
func nearestCertificateRoutes(fallback Certificate, selected map[string]Certificate) []certificateSuffixRoute {
	pairs := make(map[string]Certificate)
	multiple := false
	for san, pair := range selected {
		multiple = multiple || pair.ID != fallback.ID
		name := strings.TrimPrefix(san, "*.")
		domain, err := publicsuffix.EffectiveTLDPlusOne(name)
		if err != nil {
			continue
		}
		for {
			old, ok := pairs[name]
			if !ok || pair.ID == fallback.ID || old.ID != fallback.ID && certificateStableLess(pair, old) {
				pairs[name] = pair
			}
			if name == domain {
				break
			}
			_, name, _ = strings.Cut(name, ".")
		}
	}
	if !multiple {
		return nil // The single pair is already served for every SNI by default.
	}
	routes := make([]certificateSuffixRoute, 0, len(pairs))
	for suffix, pair := range pairs {
		routes = append(routes, certificateSuffixRoute{suffix, pair})
	}
	sort.Slice(routes, func(i, j int) bool {
		a, b := routes[i].suffix, routes[j].suffix
		if da, db := strings.Count(a, "."), strings.Count(b, "."); da != db {
			return da > db
		}
		return a < b
	})
	return routes
}
