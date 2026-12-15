package web

import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestLocalOnly(t *testing.T) {
	h := LocalOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	cases := []struct {
		host, origin, site string
		want               int
	}{
		{"127.0.0.1:18990", "", "", 200},
		{"localhost:18990", "http://localhost:18990", "same-origin", 200},
		{"[::1]:18990", "", "", 200},
		{"evil.example:18990", "", "", 403},                  // DNS rebinding
		{"127.0.0.1:18990", "https://evil.example", "", 403}, // another site
		{"127.0.0.1:18990", "", "cross-site", 403},
		{"127.0.0.1.evil.example", "", "", 403},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/", nil)
		r.Host = c.host
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		if c.site != "" {
			r.Header.Set("Sec-Fetch-Site", c.site)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%+v: got %d", c, w.Code)
		}
	}
}

func TestFailGate(t *testing.T) {
	g := NewFailGate(2)
	results := make(chan bool, 5)
	for i := 0; i < 5; i++ {
		go func() { results <- g.Fail(200 * time.Millisecond) }()
	}
	delayed, refused := 0, 0
	for i := 0; i < 5; i++ {
		if <-results {
			delayed++
		} else {
			refused++
		}
	}
	if delayed != 2 || refused != 3 {
		t.Fatalf("delayed %d refused %d", delayed, refused)
	}
}

func TestPrivateSource(t *testing.T) {
	for ip, want := range map[string]bool{
		"192.168.1.5": true, "10.0.0.1": true, "172.16.3.4": true, "100.101.1.2": true,
		"127.0.0.1": true, "fe80::1": true, "8.8.8.8": false, "100.128.0.1": false,
	} {
		if got := PrivateSource(net.ParseIP(ip)); got != want {
			t.Errorf("%s: %v", ip, got)
		}
	}
}
