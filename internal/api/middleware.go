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
// allowedHosts are extra host names (or origins like "https://kan.example.com")
// to accept besides localhost, IP addresses, and this machine's local hostname.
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
				"kan serve answers to localhost, an IP address or this machine's local hostname, so that another " +
				"site's DNS cannot point a browser at it. To use this name, restart with --allow-host " + hostName(r.Host) + "."})
			return
		}

		if strings.HasPrefix(r.URL.Path, "/api/") && !sameOriginWithHosts(r, hosts) {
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
	return sameOriginWithHosts(r, nil)
}

func sameOriginWithHosts(r *http.Request, hosts hostAllowlist) bool {
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") ||
			u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return false
		}
		if !hosts.allowsOriginScheme(r, u.Scheme) {
			return false
		}
		return sameHostPort(u.Scheme, u.Host, r.Host)
	}
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
		return true
	}
	return false
}

// sameHostPort compares an Origin's host[:port] against the request's Host
// header, normalizing case, trailing dots, and the scheme's default port.
func sameHostPort(scheme, originHost, reqHost string) bool {
	oh, op := splitHostEffectivePort(originHost, scheme)
	rh, rp := splitHostEffectivePort(reqHost, scheme)
	return oh != "" && oh == rh && op == rp
}

func splitHostEffectivePort(hostport, scheme string) (string, string) {
	host := hostport
	port := ""
	if h, p, err := net.SplitHostPort(hostport); err == nil {
		host, port = h, p
	}
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(host, "["), "]"), "."))
	if port == "" {
		if scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return host, port
}

type hostRule struct {
	// scheme pins the accepted Origin scheme ("http" or "https"); empty allows
	// both so bare --allow-host entries work behind TLS proxies.
	scheme string
}

type hostAllowlist map[string]hostRule

func newHostAllowlist(extra []string) hostAllowlist {
	hosts := hostAllowlist{"localhost": {scheme: "http"}}
	if name, err := os.Hostname(); err == nil && name != "" {
		// Trust only the single-label name and its mDNS .local form, never a
		// dotted ISP/public FQDN that external DNS could resolve.
		label, _, _ := strings.Cut(name, ".")
		if label = hostName(label); label != "" {
			hosts[label] = hostRule{scheme: "http"}
			hosts[label+".local"] = hostRule{scheme: "http"}
		}
	}
	for _, entry := range extra {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		scheme := ""
		if u, err := url.Parse(entry); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
			scheme = u.Scheme
			entry = u.Host
		}
		name := hostName(entry)
		if name == "" {
			continue
		}
		hosts[name] = hostRule{scheme: scheme}
	}
	return hosts
}

func (hosts hostAllowlist) allows(hostHeader string) bool {
	name := hostName(hostHeader)
	if _, err := netip.ParseAddr(name); err == nil {
		// DNS rebinding needs a name the attacker controls. An address is not one.
		return true
	}
	_, ok := hosts[name]
	return ok
}

func (hosts hostAllowlist) allowsOriginScheme(r *http.Request, originScheme string) bool {
	if r.TLS != nil {
		return originScheme == "https"
	}
	if hosts == nil {
		// Standalone upgrader check without Guard's allowlist: accept http or https.
		return true
	}
	name := hostName(r.Host)
	if rule, ok := hosts[name]; ok {
		return rule.scheme == "" || rule.scheme == originScheme
	}
	// IP literals served directly over plain HTTP accept only http origins.
	return originScheme == "http"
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
