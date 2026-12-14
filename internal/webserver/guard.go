package webserver

import (
	"net"
	"net/http"
	"net/url"

	"github.com/gin-gonic/gin"
)

// loopbackHosts are the Host values allowed on /api requests, after the port
// is stripped. Both spellings of the IPv6 loopback are listed because
// stripHostPort may leave the brackets on (a bare "[::1]" has no port to
// split).
var loopbackHosts = map[string]bool{
	"127.0.0.1": true,
	"localhost": true,
	"::1":       true,
	"[::1]":     true,
}

// Guard enforces spec §7.4 cross-origin protection on /api requests: the
// Host must be loopback (DNS-rebinding) unless allowRemote was explicitly
// enabled, and, when an Origin header is present, the origin's host must
// equal the request Host verbatim — the Vite dev proxy forwards both
// unchanged, so it passes, while a drive-by page from another origin does
// not. Requests without an Origin (curl) are allowed when the Host check
// passes. Non-/api paths pass through untouched.
func Guard(allowRemote bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !isAPIPath(c.Request.URL.Path) {
			c.Next()
			return
		}
		req := c.Request
		if !allowRemote && !loopbackHosts[stripHostPort(req.Host)] {
			abortJSON(c, http.StatusForbidden, "host_not_loopback",
				"request host is not a loopback address")
			return
		}
		if origin := req.Header.Get("Origin"); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || u.Host != req.Host {
				abortJSON(c, http.StatusForbidden, "origin_mismatch",
					"origin does not match request host")
				return
			}
		}
		c.Next()
	}
}

// stripHostPort returns host without its port; a host with no port (or an
// unparseable one) is returned unchanged.
func stripHostPort(host string) string {
	h, _, err := net.SplitHostPort(host)
	if err != nil {
		return host
	}
	return h
}
