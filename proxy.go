package httpx

import (
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

// parseTrustedProxies parses the Config.TrustedProxies list. Each entry must be
// a CIDR prefix; a bare address is rejected rather than assumed to be a host
// prefix, because the configuration is explicit. An entry that does not parse
// becomes a ConfigError reported by Validate instead of being silently
// ignored.
func parseTrustedProxies(values []string) ([]netip.Prefix, []error) {
	prefixes := make([]netip.Prefix, 0, len(values))
	var errs []error
	for _, raw := range values {
		prefix, err := netip.ParsePrefix(strings.TrimSpace(raw))
		if err != nil {
			errs = append(errs, &ConfigError{
				Field:   "TrustedProxies",
				Value:   raw,
				Problem: "not a CIDR prefix",
			})
			continue
		}
		prefixes = append(prefixes, prefix.Masked())
	}
	return prefixes, errs
}

// trustedProxyMiddleware consults forwarded fields only from a trusted peer.
// The nearest proxy must append or overwrite its own scheme value.
func trustedProxyMiddleware(prefixes []netip.Prefix) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			peer, ok := peerAddress(req.RemoteAddr)
			if !ok || !trusted(peer, prefixes) {
				next.ServeHTTP(w, req)
				return
			}

			clone := req.Clone(req.Context())
			if client, ok := forwardedClient(req.Header.Values("X-Forwarded-For"), prefixes); ok {
				clone.RemoteAddr = client.String()
			}
			switch proto := strings.ToLower(lastForwarded(req.Header.Values("X-Forwarded-Proto"))); proto {
			case "http", "https":
				clone.URL.Scheme = proto
			}
			next.ServeHTTP(w, clone)
		})
	}
}

// peerAddress reads the host from a RemoteAddr. net/http writes host:port; a
// bare address is accepted too so an in-memory request behaves the same way.
func peerAddress(remoteAddr string) (netip.Addr, bool) {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	address, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil {
		return netip.Addr{}, false
	}
	return address, true
}

func trusted(peer netip.Addr, prefixes []netip.Prefix) bool {
	for _, prefix := range prefixes {
		if prefix.Contains(peer) {
			return true
		}
	}
	return false
}

// forwardedClient reads the hops from the nearest one outwards and returns the
// first untrusted address. A malformed hop hides who wrote the entries to its
// left, so the last hop before it is the furthest one known.
func forwardedClient(lines []string, prefixes []netip.Prefix) (netip.Addr, bool) {
	hops := strings.Split(strings.Join(lines, ","), ",")
	var client netip.Addr
	for _, hop := range slices.Backward(hops) {
		address, err := netip.ParseAddr(strings.Trim(strings.TrimSpace(hop), "[]"))
		if err != nil {
			break
		}
		client = address
		if !trusted(address, prefixes) {
			break
		}
	}
	return client, client.IsValid()
}

func lastForwarded(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	line := lines[len(lines)-1]
	return strings.TrimSpace(line[strings.LastIndexByte(line, ',')+1:])
}
