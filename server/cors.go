package server

import (
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// cors serves browser preflights for the console's own origin and for the
// loopback-only cross-port EventSource used by `next dev`. An Origin from any
// other site receives no CORS permission and is handled by the API as usual.
func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Origin")
		permission := allowedCORSOrigin(r)
		if permission.origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", permission.origin)
			if permission.loopbackSSE {
				w.Header().Set("Access-Control-Allow-Methods", "GET,OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Last-Event-ID")
			} else {
				w.Header().Set("Access-Control-Allow-Methods", "GET,POST,PUT,PATCH,DELETE,OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, Last-Event-ID")
			}
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

type corsPermission struct {
	origin      string
	loopbackSSE bool
}

func allowedCORSOrigin(r *http.Request) corsPermission {
	values := r.Header.Values("Origin")
	if len(values) != 1 {
		return corsPermission{}
	}
	origin := strings.TrimSpace(values[0])
	u, err := url.Parse(origin)
	if err != nil || u.User != nil || u.Opaque != "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return corsPermission{}
	}
	originHost, originPort, ok := corsEndpoint(u)
	if !ok {
		return corsPermission{}
	}
	// Host is the browser-visible target, forwarded by the trusted reverse proxy.
	// The proxy's TLS termination is represented by X-Forwarded-Proto, as it is
	// for the Gate cookie's Secure attribute.
	target, err := url.Parse("//" + r.Host)
	if err != nil || target.Path != "" || target.User != nil {
		return corsPermission{}
	}
	target.Scheme = "http"
	if isHTTPS(r) {
		target.Scheme = "https"
	}
	targetHost, targetPort, ok := corsEndpoint(target)
	if !ok {
		return corsPermission{}
	}
	if strings.EqualFold(u.Scheme, target.Scheme) && originHost == targetHost && originPort == targetPort {
		return corsPermission{origin: origin}
	}
	// The dev console proxies ordinary API calls but must connect directly to
	// backend SSE streams, which Next.js otherwise buffers. Permit a different
	// loopback port only for a read-only stream on plain HTTP loopback.
	if (r.Method == http.MethodGet || r.Method == http.MethodOptions) &&
		isSSEPath(r.URL.Path) && u.Scheme == "http" && target.Scheme == "http" &&
		isLoopbackHost(originHost) && isLoopbackHost(targetHost) {
		if r.Method == http.MethodOptions {
			requested := r.Header.Get("Access-Control-Request-Method")
			if requested != "" && requested != http.MethodGet && requested != http.MethodOptions {
				return corsPermission{}
			}
		}
		return corsPermission{origin: origin, loopbackSSE: true}
	}
	return corsPermission{}
}

func corsEndpoint(u *url.URL) (host, port string, ok bool) {
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Hostname() == "" {
		return "", "", false
	}
	host = strings.ToLower(u.Hostname())
	port = u.Port()
	if port == "" {
		if scheme == "https" {
			return host, "443", true
		}
		return host, "80", true
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return "", "", false
	}
	return host, strconv.Itoa(n), true
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.IsLoopback()
	}
	return ip.IsLoopback()
}
