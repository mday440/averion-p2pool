package worker

import (
	_ "embed"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/mday440/averion-p2pool/internal/config"
)

//go:embed worker.html
var page []byte

// LocalPort is where the worker's own page and control API listen (127.0.0.1 only).
const LocalPort = 18992

// Handler serves the worker's local setup/status page and the control API
// used by the tray / menu bar apps.
func (a *Agent) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Write(page)
	})
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, a.Status())
	})
	mux.HandleFunc("/api/settings", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			c := a.store.Get().Worker
			c.FleetToken = strings.Repeat("•", min(len(c.FleetToken), 8)) // never sent back in full
			writeJSON(w, c)
			return
		}
		if !guard(w, r) {
			return
		}
		var in config.Worker
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
			fail(w, err.Error())
			return
		}
		cur := a.store.Get().Worker
		in.HostAddr = strings.TrimSpace(in.HostAddr)
		in.FleetToken = strings.TrimSpace(in.FleetToken)
		if in.FleetToken == "" || strings.HasPrefix(in.FleetToken, "•") {
			in.FleetToken = cur.FleetToken // unchanged
		}
		if in.Name = strings.TrimSpace(in.Name); in.Name == "" {
			in.Name = cur.Name
		}
		if err := Validate(in); err != nil {
			fail(w, err.Error())
			return
		}
		if err := a.store.Update(func(c *config.Config) { c.Worker = in }); err != nil {
			fail(w, err.Error())
			return
		}
		a.mu.Lock()
		a.target = "" // reconnect with new settings
		a.mu.Unlock()
		go a.tick()
		writeJSON(w, map[string]bool{"saved": true})
	})
	mux.HandleFunc("/api/discover", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, Discover(1500*time.Millisecond))
	})
	mux.HandleFunc("/api/pair", func(w http.ResponseWriter, r *http.Request) {
		if !guard(w, r) {
			return
		}
		var in struct {
			HostAddr  string `json:"host_addr"`
			FleetPort int    `json:"fleet_port"`
			Code      string `json:"code"`
			Name      string `json:"name"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in); err != nil {
			fail(w, err.Error())
			return
		}
		if err := a.Pair(in.HostAddr, in.FleetPort, in.Code, in.Name); err != nil {
			fail(w, err.Error())
			return
		}
		writeJSON(w, map[string]bool{"paired": true})
	})
	mux.HandleFunc("/api/pause", func(w http.ResponseWriter, r *http.Request) {
		if guard(w, r) {
			a.SetPaused(true)
			writeJSON(w, a.Status())
		}
	})
	mux.HandleFunc("/api/resume", func(w http.ResponseWriter, r *http.Request) {
		if guard(w, r) {
			a.SetPaused(false)
			writeJSON(w, a.Status())
		}
	})
	return localOnly(mux)
}

func guard(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost || r.Header.Get("X-Averion") != "1" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return false
	}
	return true
}

func fail(w http.ResponseWriter, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func localOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if host != "127.0.0.1" && host != "localhost" && host != "::1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
