// Package worker runs XMRig on a fleet machine, pointed at the host's P2Pool,
// and checks in with the host so the dashboard can show and control it.
package worker

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mday440/averion-p2pool/internal/config"
	"github.com/mday440/averion-p2pool/internal/fetch"
	"github.com/mday440/averion-p2pool/internal/proc"
	"github.com/mday440/averion-p2pool/internal/xmrig"
)

var Version = "dev"

// CheckinEvery is how often the worker reports to the host.
var CheckinEvery = 15 * time.Second

const apiPort = 18993 // XMRig's local stats API on worker machines

type Agent struct {
	store *config.Store
	dir   string
	id    string
	miner *proc.Proc
	tok   string

	mu         sync.Mutex
	localPause bool
	hostOK     bool
	hostMsg    string
	lastErr    string
	target     string // host:stratum xmrig is pointed at
	stats      xmrig.Stats
	installing bool
}

func New(store *config.Store) (*Agent, error) {
	dir, err := config.Dir()
	if err != nil {
		return nil, err
	}
	a := &Agent{store: store, dir: dir, miner: proc.New("xmrig"), tok: config.NewToken()}
	a.miner.StopTimeout = 5 * time.Second
	a.id, err = loadID(dir)
	return a, err
}

func loadID(dir string) (string, error) {
	p := filepath.Join(dir, "worker-id")
	if b, err := os.ReadFile(p); err == nil && len(strings.TrimSpace(string(b))) >= 8 {
		return strings.TrimSpace(string(b)), nil
	}
	id := config.NewToken()
	return id, os.WriteFile(p, []byte(id), 0o600)
}

// Validate checks the worker settings.
func Validate(w config.Worker) error {
	if strings.TrimSpace(w.HostAddr) == "" {
		return errors.New("enter the host computer's address")
	}
	if strings.ContainsAny(w.HostAddr, ":/ ") && net.ParseIP(w.HostAddr) == nil {
		return errors.New("enter just the address (no http://, no port)")
	}
	if len(w.FleetToken) < 16 {
		return errors.New("paste the fleet token from the host dashboard")
	}
	if w.FleetPort <= 0 || w.FleetPort > 65535 {
		return errors.New("fleet port must be 1-65535")
	}
	return nil
}

// Run checks in forever. It returns only if stop is closed.
func (a *Agent) Run(stop <-chan struct{}) {
	t := time.NewTicker(CheckinEvery)
	defer t.Stop()
	a.tick()
	for {
		select {
		case <-stop:
			a.miner.Stop()
			return
		case <-t.C:
			a.tick()
		}
	}
}

type checkinResp struct {
	Mine        bool   `json:"mine"`
	StratumPort int    `json:"stratum_port"`
	Message     string `json:"message"`
}

func (a *Agent) tick() {
	c := a.store.Get().Worker
	if err := Validate(c); err != nil {
		a.setErr(err.Error())
		return
	}
	st, _ := xmrig.Read(apiPort, a.tok)
	a.mu.Lock()
	a.stats = st
	paused := a.localPause
	a.mu.Unlock()

	body, _ := json.Marshal(map[string]any{
		"id": a.id, "name": c.Name, "os": runtime.GOOS + "/" + runtime.GOARCH,
		"version": Version, "mining": a.miner.Wanted() && !paused, "stats": st,
	})
	url := fmt.Sprintf("http://%s/fleet/checkin", net.JoinHostPort(c.HostAddr, strconv.Itoa(c.FleetPort)))
	req, _ := http.NewRequest("POST", url, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Fleet-Token", c.FleetToken)
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		a.mu.Lock()
		a.hostOK, a.hostMsg = false, "can't reach the host at "+c.HostAddr
		a.mu.Unlock()
		return // keep XMRig as it is; it reconnects on its own
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		a.mu.Lock()
		a.hostOK, a.hostMsg = false, "the host rejected the fleet token"
		a.mu.Unlock()
		a.miner.Stop()
		return
	}
	var r checkinResp
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&r) != nil {
		a.mu.Lock()
		a.hostOK, a.hostMsg = false, "unexpected answer from the host ("+resp.Status+")"
		a.mu.Unlock()
		return
	}
	a.mu.Lock()
	a.hostOK, a.hostMsg = true, r.Message
	a.mu.Unlock()

	if !r.Mine || paused {
		if a.miner.Wanted() {
			a.miner.Stop()
		}
		return
	}
	target := net.JoinHostPort(c.HostAddr, strconv.Itoa(r.StratumPort))
	a.mu.Lock()
	same := a.target == target
	busy := a.installing
	a.mu.Unlock()
	if (a.miner.Wanted() && same) || busy {
		return
	}
	go a.startMiner(target, c)
}

func (a *Agent) startMiner(target string, c config.Worker) {
	a.mu.Lock()
	a.installing = true
	a.mu.Unlock()
	defer func() { a.mu.Lock(); a.installing = false; a.mu.Unlock() }()

	tools := filepath.Join(a.dir, "tools")
	os.MkdirAll(tools, 0o755)
	path, err := fetch.Ensure(tools, fetch.XMRig, func(f string, v ...any) { fmt.Printf(f+"\n", v...) })
	if err != nil {
		a.setErr(err.Error())
		return
	}
	a.miner.Stop()
	a.miner.Start(path, xmrig.Args(target, c.Name, c.Threads, apiPort, a.tok), filepath.Dir(path))
	a.mu.Lock()
	a.target, a.lastErr = target, ""
	a.mu.Unlock()
}

func (a *Agent) setErr(s string) {
	a.mu.Lock()
	a.lastErr = s
	a.mu.Unlock()
}

// SetPaused pauses or resumes mining on this machine only.
func (a *Agent) SetPaused(p bool) {
	a.mu.Lock()
	a.localPause = p
	a.mu.Unlock()
	if p {
		a.miner.Stop()
	} else {
		go a.tick()
	}
}

// Status is shown by the worker's local page and its menu bar / tray icon.
type Status struct {
	Version string      `json:"version"`
	Name    string      `json:"name"`
	Host    string      `json:"host"`
	HostOK  bool        `json:"host_ok"`
	Message string      `json:"message,omitempty"`
	Error   string      `json:"error,omitempty"`
	Mining  bool        `json:"mining"`
	Paused  bool        `json:"paused"`
	Stats   xmrig.Stats `json:"stats"`
	Log     []string    `json:"log"`
}

func (a *Agent) Status() Status {
	c := a.store.Get().Worker
	ps := a.miner.Status(100)
	a.mu.Lock()
	defer a.mu.Unlock()
	return Status{
		Version: Version, Name: c.Name, Host: c.HostAddr, HostOK: a.hostOK,
		Message: a.hostMsg, Error: a.lastErr, Mining: ps.State == proc.Running,
		Paused: a.localPause, Stats: a.stats, Log: ps.Log,
	}
}
