package host

import (
	_ "embed"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mday440/averion-p2pool/internal/config"
	"github.com/mday440/averion-p2pool/internal/rules"
)

//go:embed dashboard.html
var dashboardHTML []byte

// DashboardHandler serves the local-only dashboard. Requests must come to a
// loopback Host name (blocks DNS rebinding) and state-changing calls must
// carry the X-Averion header (a web page on another site cannot add it
// without a CORS preflight, which is refused).
func (h *Host) DashboardHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Write(dashboardHTML)
	})
	mux.HandleFunc("/api/state", func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.URL.Query().Get("log"))
		writeJSON(w, h.State(n))
	})
	mux.HandleFunc("/api/fleet-info", func(w http.ResponseWriter, r *http.Request) {
		c := h.store.Get().Host
		code, exp := h.pair.Current()
		info := map[string]any{"token": c.FleetToken, "port": c.FleetPort, "addresses": localAddrs(), "pair_code": code}
		if code != "" {
			info["pair_expires"] = exp
		}
		writeJSON(w, info)
	})
	mux.HandleFunc("/api/settings", post(func(r *http.Request) (any, error) {
		var in config.Host
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			return nil, err
		}
		in.Wallet = strings.TrimSpace(in.Wallet)
		if err := ValidateSettings(in); err != nil {
			return nil, err
		}
		err := h.store.Update(func(c *config.Config) {
			old := c.Host
			c.Host = in
			// Not editable from this form:
			c.Host.FleetToken, c.Host.DashboardPort, c.Host.FleetPort = old.FleetToken, old.DashboardPort, old.FleetPort
			c.Host.DefaultRules, c.Host.MachineRules = old.DefaultRules, old.MachineRules
		})
		return map[string]bool{"saved": true}, err
	}))
	mux.HandleFunc("/api/start", post(func(*http.Request) (any, error) { return ok(), h.Start() }))
	mux.HandleFunc("/api/stop", post(func(*http.Request) (any, error) { go h.Stop(); return ok(), nil }))
	mux.HandleFunc("/api/worker", post(func(r *http.Request) (any, error) {
		var in struct{ ID, Action string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			return nil, err
		}
		switch in.Action {
		case "pause", "resume":
			if !h.setPaused(in.ID, in.Action == "pause") {
				return nil, errors.New("unknown worker")
			}
		case "forget":
			h.forget(in.ID)
		default:
			return nil, errors.New("unknown action")
		}
		return ok(), nil
	}))
	mux.HandleFunc("/api/pair-code", post(func(*http.Request) (any, error) {
		code, exp := h.pair.New()
		h.logf("pairing code created (valid until %s)", exp.Format("15:04"))
		return map[string]any{"pair_code": code, "pair_expires": exp}, nil
	}))
	mux.HandleFunc("/api/pair-cancel", post(func(*http.Request) (any, error) { h.pair.Cancel(); return ok(), nil }))
	mux.HandleFunc("/api/rules", post(func(r *http.Request) (any, error) {
		var in struct {
			ID    string      `json:"id"` // "" = fleet defaults
			Rules rules.Rules `json:"rules"`
			Reset bool        `json:"reset"` // machine goes back to the defaults
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			return nil, err
		}
		if in.ID != "" && !validID.MatchString(in.ID) {
			return nil, errors.New("unknown machine")
		}
		if !in.Reset {
			if err := in.Rules.Validate(); err != nil {
				return nil, err
			}
		}
		return ok(), h.store.Update(func(c *config.Config) {
			switch {
			case in.ID == "":
				c.Host.DefaultRules = in.Rules
			case in.Reset:
				delete(c.Host.MachineRules, in.ID)
			default:
				if c.Host.MachineRules == nil {
					c.Host.MachineRules = map[string]rules.Rules{}
				}
				c.Host.MachineRules[in.ID] = in.Rules
			}
		})
	}))
	mux.HandleFunc("/api/rotate-token", post(func(*http.Request) (any, error) {
		return ok(), h.store.Update(func(c *config.Config) { c.Host.FleetToken = config.NewToken() })
	}))
	return localOnly(mux)
}

// FleetHandler serves the worker check-in API (reachable from the LAN/VPN).
func (h *Host) FleetHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/fleet/pair", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		var in struct {
			Code string `json:"code"`
			Name string `json:"name"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in) != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if !h.pair.Check(in.Code) {
			time.Sleep(time.Second) // slow down guessing
			http.Error(w, "that pairing code is wrong or has expired; make a new one on the host", http.StatusUnauthorized)
			return
		}
		c := h.store.Get().Host
		addr, _, _ := net.SplitHostPort(r.RemoteAddr)
		name := in.Name
		if len(name) > 64 {
			name = name[:64]
		}
		h.logf("paired a new machine %q from %s", name, addr)
		writeJSON(w, map[string]any{"fleet_token": c.FleetToken, "fleet_port": c.FleetPort, "stratum_port": c.StratumPort})
	})
	mux.HandleFunc("/fleet/checkin", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		if !tokenOK(r.Header.Get("X-Fleet-Token"), h.store.Get().Host.FleetToken) {
			time.Sleep(500 * time.Millisecond) // slow down guessing
			http.Error(w, "wrong fleet token", http.StatusUnauthorized)
			return
		}
		var req checkinReq
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil || !validID.MatchString(req.ID) {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if len(req.Name) > 64 {
			req.Name = req.Name[:64]
		}
		addr, _, _ := net.SplitHostPort(r.RemoteAddr)
		writeJSON(w, h.checkin(addr, req))
	})
	return mux
}

var validID = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)

func ok() map[string]bool { return map[string]bool{"ok": true} }

func post(fn func(*http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("X-Averion") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		out, err := fn(r)
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, out)
	}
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

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

// localAddrs lists this computer's non-loopback IPv4 addresses, so the user
// knows what to type into a worker (Tailscale addresses are 100.x).
func localAddrs() []string {
	var out []string
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
				out = append(out, ipn.IP.String())
			}
		}
	}
	return out
}
