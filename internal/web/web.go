// Package web holds the HTTP protections shared by the host dashboard, the
// fleet API and the worker page.
package web

import (
	"net"
	"net/http"
	"net/url"
	"time"
)

// NewServer returns an http.Server with time and size limits, so slow or
// oversized requests can't tie it up.
func NewServer(h http.Handler) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
}

func isLoopbackName(h string) bool {
	if hh, _, err := net.SplitHostPort(h); err == nil {
		h = hh
	}
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// LocalOnly serves a page that only this computer's own browser may use.
// It refuses requests whose Host isn't a loopback name (blocks DNS
// rebinding) and requests sent by another website (Origin or
// Sec-Fetch-Site), on top of the X-Averion header that state-changing
// calls already require.
func LocalOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackName(r.Host) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if o := r.Header.Get("Origin"); o != "" && o != "null" {
			u, err := url.Parse(o)
			if err != nil || !isLoopbackName(u.Host) {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
		}
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// PageHeaders sets browser security headers for the app's own pages.
func PageHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
}

// FailGate slows down wrong guesses (tokens, pairing codes) without letting
// a flood of them pile up: at most n are being delayed at once, and the rest
// are refused straight away.
type FailGate chan struct{}

func NewFailGate(n int) FailGate { return make(FailGate, n) }

// Fail delays the response to a wrong guess. It reports false if too many
// are already waiting, in which case the caller should answer 429.
func (g FailGate) Fail(d time.Duration) bool {
	select {
	case g <- struct{}{}:
		time.Sleep(d)
		<-g
		return true
	default:
		return false
	}
}

// PrivateSource reports whether ip is on a local network (private ranges,
// loopback, link-local or the 100.64/10 range Tailscale uses).
func PrivateSource(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() {
		return true
	}
	_, cgnat, _ := net.ParseCIDR("100.64.0.0/10")
	return cgnat.Contains(ip)
}
