package httpx

import (
	"net"
	"net/http"
	"net/netip"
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

// trustedProxyMiddleware believes X-Forwarded-For and X-Forwarded-Proto only
// when the immediate peer is in the configured prefix list. Untrusted peers
// keep their own RemoteAddr and scheme, so a client cannot spoof either.
//
// A trusted request has its RemoteAddr replaced by the leftmost
// X-Forwarded-For address, which is the original client as recorded by the
// first proxy, and its URL scheme replaced by X-Forwarded-Proto. The forwarded
// headers stay on the request for a downstream caller to inspect.
func trustedProxyMiddleware(prefixes []netip.Prefix) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			peer, ok := peerAddress(req.RemoteAddr)
			if !ok || !trusted(peer, prefixes) {
				next.ServeHTTP(w, req)
				return
			}

			clone := req.Clone(req.Context())
			if client, ok := forwardedClient(req.Header.Values("X-Forwarded-For")); ok {
				clone.RemoteAddr = client.String()
			}
			switch proto := strings.ToLower(strings.TrimSpace(req.Header.Get("X-Forwarded-Proto"))); proto {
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

// forwardedClient returns the first address in the X-Forwarded-For list. The
// list may arrive as several header lines; they are read in order, which is
// also the order proxies append to.
func forwardedClient(lines []string) (netip.Addr, bool) {
	for _, line := range lines {
		for value := range strings.SplitSeq(line, ",") {
			value = strings.TrimSpace(value)
			if value == "" {
				continue
			}
			address, err := netip.ParseAddr(strings.Trim(value, "[]"))
			if err != nil {
				return netip.Addr{}, false
			}
			return address, true
		}
	}
	return netip.Addr{}, false
}
