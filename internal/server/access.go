package server

// Who may talk to the board from a BROWSER (F27-01).
//
// The board has no login unless started with -users (auth.go, 2026-12-22): it is
// reached by people on the network and by our own tools. Until 2026-12-01 it also answered every origin with
// `Access-Control-Allow-Origin: *` and allowed every write method, which added a
// third audience nobody chose — any web page open in a browser on a machine that
// can reach it. Such a page could read the board (customer names, cases), write
// tickets, and, because it runs on this machine, post a code-review verdict
// through the loopback-only review endpoint.
//
// Three checks close that, and all three are needed:
//
//  1. CORS only for allowlisted origins (-allow-origin). The SPA is served
//     same-origin by this binary, so production needs none; `next dev` on its own
//     port is the one cross-origin caller we have.
//  2. A write carrying a foreign Origin is refused, whatever CORS says. CORS
//     only governs what a page may READ and which requests need a preflight; a
//     "simple" request (text/plain, multipart/form-data, form-urlencoded) is
//     SENT cross-site with no preflight at all. decode() also refuses a JSON body
//     not labelled application/json, so a text/plain JSON POST cannot slip past.
//  3. The Host header must be an IP literal, localhost, or a configured name
//     (-allow-host). DNS rebinding points a hostile NAME at 127.0.0.1; the
//     browser then treats it as same-origin and sends that name as Host. An IP
//     literal cannot be rebound, so it is accepted unconfigured — which matters
//     because this PC's address differs between home and office, and the mirror
//     and the career board are served by IP.
//
// Server-to-server callers (the chat relay, commit-review, curl) send no Origin and an IP or
// localhost Host, so none of this touches them.

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

// Access is the browser-facing policy. The zero value is the safe default:
// no cross-origin caller, and only IP-literal or localhost Host names.
type Access struct {
	// Origins allowed to call the API cross-origin, exactly as a browser sends
	// them: scheme://host[:port], e.g. http://localhost:3000.
	Origins []string
	// Hosts are extra DNS names this board may be reached by (no port).
	Hosts []string
}

// WithAccess sets the browser policy and returns the handler, for chaining.
func (h *Handler) WithAccess(a Access) *Handler {
	h.origins = map[string]bool{}
	for _, o := range a.Origins {
		if o = strings.TrimRight(strings.TrimSpace(o), "/"); o != "" {
			h.origins[strings.ToLower(o)] = true
		}
	}
	h.hosts = map[string]bool{}
	for _, n := range a.Hosts {
		if n = strings.TrimSpace(n); n != "" {
			h.hosts[strings.ToLower(n)] = true
		}
	}
	return h
}

// hostAllowed is check 3. The port is ignored: rebinding is about the name.
func (h *Handler) hostAllowed(hostHeader string) bool {
	if hostHeader == "" {
		// HTTP/1.0 without Host. No browser sends this, so it cannot be a
		// rebinding attack; refusing it would only break old tools.
		return true
	}
	name := hostHeader
	if host, _, err := net.SplitHostPort(hostHeader); err == nil {
		name = host
	}
	// A trailing dot is the same name, fully qualified ("localhost.").
	name = strings.TrimSuffix(strings.ToLower(strings.Trim(name, "[]")), ".")
	if net.ParseIP(name) != nil || name == "localhost" {
		return true
	}
	return h.hosts[name]
}

// hostOnly strips the port from a Host header, for the error message.
func hostOnly(h string) string {
	if host, _, err := net.SplitHostPort(h); err == nil {
		return host
	}
	return h
}

// originAllowed reports whether a request's Origin may write: absent (not a
// browser, or a same-origin GET-style navigation), the board's own origin, or
// allowlisted. "null" (sandboxed frames, file://) is none of those.
func (h *Handler) originAllowed(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		// Older browsers omit Origin on some same-origin requests; Fetch
		// Metadata still says when a request came from another site.
		return r.Header.Get("Sec-Fetch-Site") != "cross-site"
	}
	if h.origins[strings.ToLower(strings.TrimRight(origin, "/"))] {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

// corsHeaders adds the CORS response headers for an allowlisted origin only.
// It reports whether it did, so a preflight from anywhere else can be refused.
func (h *Handler) corsHeaders(w http.ResponseWriter, r *http.Request) bool {
	origin := r.Header.Get("Origin")
	w.Header().Add("Vary", "Origin")
	if origin == "" || !h.origins[strings.ToLower(strings.TrimRight(origin, "/"))] {
		return false
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, PUT, DELETE, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	return true
}

func isWrite(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	return true
}
