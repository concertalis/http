package httpx

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// corsMiddleware applies an explicit CORSPolicy. It never invents a policy: the
// caller supplies the allowed origins, and an empty origin list means the
// middleware is not installed at all, so no CORS header is ever written by
// accident.
//
// An origin is allowed by exact match, or by an explicit "*" entry with
// credentials disabled. A preflight request is answered with
// 204 only when its origin, method and requested headers are all allowed;
// otherwise the request falls through to the router, so an unregistered
// OPTIONS surface reads as a normal 405 rather than a silent success.
func corsMiddleware(policy CORSPolicy) Middleware {
	allowAnyOrigin := slices.Contains(policy.AllowedOrigins, "*")
	allowAnyHeader := slices.Contains(policy.AllowedHeaders, "*")
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			origin := req.Header.Get("Origin")
			if origin == "" {
				next.ServeHTTP(w, req)
				return
			}

			header := w.Header()
			// Any response that consults Origin must vary on it, including the
			// disallowed case, or a shared cache can mix two policies.
			header.Add("Vary", "Origin")

			allowed := allowAnyOrigin || slices.Contains(policy.AllowedOrigins, origin)
			if !allowed {
				next.ServeHTTP(w, req)
				return
			}

			allowedOrigin := origin
			if allowAnyOrigin {
				allowedOrigin = "*"
			}
			header.Set("Access-Control-Allow-Origin", allowedOrigin)
			if policy.AllowCredentials {
				header.Set("Access-Control-Allow-Credentials", "true")
			}

			if !isPreflight(req) {
				next.ServeHTTP(w, req)
				return
			}

			header.Add("Vary", "Access-Control-Request-Method")
			header.Add("Vary", "Access-Control-Request-Headers")

			method := req.Header.Get("Access-Control-Request-Method")
			if !slices.Contains(policy.AllowedMethods, method) {
				next.ServeHTTP(w, req)
				return
			}
			if !headersAllowed(policy.AllowedHeaders, allowAnyHeader, req.Header.Values("Access-Control-Request-Headers")) {
				next.ServeHTTP(w, req)
				return
			}

			if len(policy.AllowedMethods) > 0 {
				header.Set("Access-Control-Allow-Methods", strings.Join(policy.AllowedMethods, ", "))
			}
			header.Set("Access-Control-Allow-Headers", allowedHeaders(policy, allowAnyHeader, req.Header.Get("Access-Control-Request-Headers")))
			if policy.MaxAge > 0 {
				header.Set("Access-Control-Max-Age", strconv.FormatInt(int64(policy.MaxAge.Seconds()), 10))
			}
			w.WriteHeader(http.StatusNoContent)
		})
	}
}

func invalidCredentialedCORS(policy CORSPolicy) bool {
	return policy.AllowCredentials && slices.Contains(policy.AllowedOrigins, "*")
}

func isPreflight(req *http.Request) bool {
	return req.Method == http.MethodOptions && req.Header.Get("Access-Control-Request-Method") != ""
}

// headersAllowed reports whether every requested header is in the explicit
// allowlist. The Access-Control-Request-Headers header carries a comma-separated
// list spread across one or more header lines.
func headersAllowed(allowed []string, allowAny bool, lines []string) bool {
	if allowAny {
		return true
	}
	for _, line := range lines {
		for name := range strings.SplitSeq(line, ",") {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			if !containsFold(allowed, name) {
				return false
			}
		}
	}
	return true
}

// allowedHeaders renders the response allowlist. A "*" entry becomes "*" only
// when credentials are off; with credentials the request's explicit list is
// echoed, because browsers reject a wildcard there.
func allowedHeaders(policy CORSPolicy, allowAny bool, requested string) string {
	if allowAny && policy.AllowCredentials {
		return strings.TrimSpace(requested)
	}
	return strings.Join(policy.AllowedHeaders, ", ")
}

func containsFold(values []string, want string) bool {
	return slices.ContainsFunc(values, func(value string) bool {
		return strings.EqualFold(value, want)
	})
}
