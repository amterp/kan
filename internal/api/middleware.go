package api

import (
	"bufio"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"
)

// maxRequestBodyBytes caps a request body. The largest legitimate body is one
// card with its comments and history.
const maxRequestBodyBytes = 10 << 20

// The API has no authentication, so what protects it from a web page open in the
// same browser is the browser's own same-origin policy. Guard keeps that policy
// intact: it sends no CORS headers, refuses API requests a browser made for
// another origin, and refuses a Host an attacker's DNS could point here, which
// would otherwise make the attacker's page same-origin with this server (DNS
// rebinding). Requests from curl and scripts carry no Origin and pass.
//
// allowedHosts are extra host names to accept besides localhost, IP addresses
// and this machine's own name.
func Guard(allowedHosts []string, next http.Handler) http.Handler {
	hosts := newHostAllowlist(allowedHosts)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("X-Frame-Options", "DENY")
		header.Set("Content-Security-Policy", "frame-ancestors 'none'")
		header.Set("Cross-Origin-Resource-Policy", "same-origin")

		if !hosts.allows(r.Host) {
			JSON(w, http.StatusForbidden, map[string]string{"error": "Host \"" + r.Host + "\" is not allowed. " +
				"kan serve answers to localhost, an IP address or this machine's hostname, so that another " +
				"site's DNS cannot point a browser at it. To use this name, restart with --allow-host " + hostName(r.Host) + "."})
			return
		}

		if strings.HasPrefix(r.URL.Path, "/api/") && !sameOrigin(r) {
			JSON(w, http.StatusForbidden, map[string]string{"error": "Cross-origin requests are not allowed. " +
				"The kan API answers only to its own web UI and to clients outside a browser."})
			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
		next.ServeHTTP(w, r)
	})
}

// sameOrigin reports whether r could have come from a page this server served,
// or from outside a browser. A browser sends Origin with every cross-origin
// request except a plain GET that a page embeds (an <img> or <script> tag);
// Sec-Fetch-Site covers those.
func sameOrigin(r *http.Request) bool {
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		return err == nil && u.Host != "" && strings.EqualFold(u.Host, r.Host)
	}
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
		return true
	}
	return false
}

type hostAllowlist map[string]bool

func newHostAllowlist(extra []string) hostAllowlist {
	hosts := hostAllowlist{"localhost": true}
	if name, err := os.Hostname(); err == nil && name != "" {
		// A machine is reached by its full name, its first label, or that label
		// under mDNS. None is a name a public DNS server can answer for.
		label, _, _ := strings.Cut(name, ".")
		extra = append([]string{name, label, label + ".local"}, extra...)
	}
	for _, name := range extra {
		if name = hostName(name); name != "" {
			hosts[name] = true
		}
	}
	return hosts
}

func (hosts hostAllowlist) allows(hostHeader string) bool {
	name := hostName(hostHeader)
	if _, err := netip.ParseAddr(name); err == nil {
		// DNS rebinding needs a name the attacker controls. An address is not one.
		return true
	}
	return hosts[name]
}

// hostName reduces a Host header or a configured host to a comparable name:
// no port, no IPv6 brackets, no trailing dot, lower case.
func hostName(hostport string) string {
	name := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		name = h
	}
	name = strings.TrimSuffix(strings.TrimPrefix(name, "["), "]")
	return strings.ToLower(strings.TrimSuffix(name, "."))
}

// Logging wraps a handler with request logging.
func Logging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()

		// Wrap response writer to capture status
		wrapped := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(wrapped, r)

		// The escaped path keeps an encoded newline from forging a log line.
		log.Printf("%s %s %d %v", r.Method, r.URL.EscapedPath(), wrapped.status, time.Since(start))
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

// Hijack implements http.Hijacker to support WebSocket upgrades.
func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	return h.Hijack()
}
