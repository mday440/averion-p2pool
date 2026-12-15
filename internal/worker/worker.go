// Package worker runs XMRig on a fleet machine, pointed at the host's P2Pool,
// checks in with the host, and enforces the fleet rules set on the host.
package worker

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	"github.com/mday440/averion-p2pool/internal/rules"
	"github.com/mday440/averion-p2pool/internal/sysinfo"
	"github.com/mday440/averion-p2pool/internal/xmrig"
)

var Version = "dev"

// CheckinEvery is how often the worker reports to the host; RuleCheckEvery is
// how often it re-checks the rules locally (so it stops quickly when someone
// starts using the computer).
var (
	CheckinEvery   = 15 * time.Second
	RuleCheckEvery = 3 * time.Second
)

const apiPort = 18993 // XMRig's local stats API on worker machines

// Probe reads battery and idle state; replaceable in tests.
var Probe = sysinfo.Read

type Agent struct {
	store *config.Store
	dir   string
	id    string
	miner *proc.Proc
	tok   string

	mu          sync.Mutex
	localPause  bool
	hostOK      bool
	hostMine    bool
	hostMsg     string
	stratumPort int
	policy      rules.Rules
	waiting     string
	lastErr     string
	target      string // host:stratum XMRig is pointed at
	threads     int    // threads XMRig was started with
	stats       xmrig.Stats
	machine     rules.Machine
	installing  bool
	soon        chan struct{} // report to the host now (state changed)
	updateXMRig bool          // a newer XMRig release was found
	avUntil     time.Time     // after an antivirus removal, don't retry before this
	lastUpdate  time.Time
}

func New(store *config.Store) (*Agent, error) {
	cfgDir, err := config.Dir()
	if err != nil {
		return nil, err
	}
	dir, err := config.DataDir()
	if err != nil {
		return nil, err
	}
	a := &Agent{store: store, dir: dir, miner: proc.New("xmrig"), tok: config.NewToken(), soon: make(chan struct{}, 1)}
	a.miner.StopTimeout = 5 * time.Second
	a.machine.IdleSecs = -1
	a.id, err = loadID(cfgDir)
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
	if err := validHost(w.HostAddr); err != nil {
		return err
	}
	if len(w.FleetToken) < 16 {
		return errors.New("pair with the host using a pairing code from its dashboard")
	}
	if w.FleetPort <= 0 || w.FleetPort > 65535 {
		return errors.New("fleet port must be 1-65535")
	}
	return nil
}

func validHost(h string) error {
	if strings.TrimSpace(h) == "" {
		return errors.New("enter the host computer's address")
	}
	return config.ValidHost(h)
}

// Run checks in and enforces rules until stop is closed.
func (a *Agent) Run(stop <-chan struct{}) {
	checkin := time.NewTicker(CheckinEvery)
	local := time.NewTicker(RuleCheckEvery)
	defer checkin.Stop()
	defer local.Stop()
	a.tick()
	for {
		select {
		case <-stop:
			a.miner.Stop()
			return
		case <-checkin.C:
			a.tick()
			a.maybeCheckUpdate()
		case <-a.soon:
			time.Sleep(2 * time.Second) // let XMRig start or stop first
			a.tick()
		case <-local.C:
			a.apply()
		}
	}
}

type checkinResp struct {
	Mine        bool        `json:"mine"`
	StratumPort int         `json:"stratum_port"`
	Message     string      `json:"message"`
	Rules       rules.Rules `json:"rules"`
}

// tick reports to the host and takes its answer.
func (a *Agent) tick() {
	c := a.store.Get().Worker
	if err := Validate(c); err != nil {
		a.mu.Lock()
		a.lastErr, a.hostOK, a.hostMine = err.Error(), false, false
		a.mu.Unlock()
		a.apply()
		return
	}
	st, _ := xmrig.Read(apiPort, a.tok)
	a.mu.Lock()
	a.stats = st
	body, _ := json.Marshal(map[string]any{
		"id": a.id, "name": c.Name, "os": runtime.GOOS + "/" + runtime.GOARCH,
		"version": Version, "mining": a.miner.Wanted(), "stats": st,
		"on_battery": a.machine.OnBattery, "idle_secs": a.machine.IdleSecs, "waiting": a.waiting,
	})
	a.mu.Unlock()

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
	var r checkinResp
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		a.mu.Lock()
		a.hostOK, a.hostMine, a.hostMsg = false, false, "the host no longer accepts this computer; pair it again"
		a.mu.Unlock()
	case resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&r) != nil:
		a.mu.Lock()
		a.hostOK, a.hostMsg = false, "unexpected answer from the host ("+resp.Status+")"
		a.mu.Unlock()
		return
	default:
		a.mu.Lock()
		a.hostOK, a.hostMine, a.hostMsg = true, r.Mine, r.Message
		a.stratumPort, a.policy = r.StratumPort, r.Rules
		if time.Now().After(a.avUntil) {
			a.lastErr = ""
		}
		a.mu.Unlock()
	}
	a.apply()
}

// apply starts or stops XMRig from the host's answer, the fleet rules and
// the local pause button.
func (a *Agent) apply() {
	a.mu.Lock()
	needProbe := a.policy.PauseOnBattery || a.policy.IdleOnly
	a.mu.Unlock()
	onBat, idle := false, -1
	if needProbe { // reading battery/idle state costs a little on macOS; skip it when unused
		onBat, idle = Probe()
	}
	c := a.store.Get().Worker
	a.mu.Lock()
	a.machine = rules.Machine{OnBattery: onBat, IdleSecs: idle}
	allowed, why := rules.Allowed(a.policy, a.machine, time.Now())
	threads := c.Threads
	if a.policy.Threads > 0 {
		threads = a.policy.Threads
	}
	want := false
	switch {
	case a.localPause:
		a.waiting = "paused on this computer"
	case !a.hostMine:
		a.waiting = a.hostMsg
		if a.waiting == "" {
			a.waiting = "waiting for the host"
		}
	case !allowed:
		a.waiting = why
	default:
		a.waiting, want = "", true
	}
	target := net.JoinHostPort(c.HostAddr, strconv.Itoa(a.stratumPort))
	same := a.target == target && a.threads == threads
	busy := a.installing
	a.mu.Unlock()

	running := a.miner.Wanted()
	if tools := filepath.Join(a.dir, "tools"); running && fetch.Removed(tools, fetch.XMRig) {
		a.miner.Stop() // it can't restart without its program file
		a.mu.Lock()
		a.lastErr, a.target = fetch.AntivirusError(tools, fetch.XMRig).Error(), ""
		a.avUntil = time.Now().Add(antivirusRetry)
		a.mu.Unlock()
		return
	}
	a.mu.Lock()
	avWait := time.Now().Before(a.avUntil)
	a.mu.Unlock()
	if avWait && !running {
		return // don't download again and again while an antivirus keeps removing it
	}
	switch {
	case !want && running:
		a.miner.Stop()
		a.reportSoon()
	case want && (!running || !same) && !busy:
		go a.startMiner(target, threads, c)
		a.reportSoon()
	}
}

func (a *Agent) reportSoon() {
	select {
	case a.soon <- struct{}{}:
	default:
	}
}

func (a *Agent) startMiner(target string, threads int, c config.Worker) {
	a.mu.Lock()
	if a.installing {
		a.mu.Unlock()
		return
	}
	a.installing = true
	a.mu.Unlock()
	defer func() { a.mu.Lock(); a.installing = false; a.mu.Unlock() }()

	tools := filepath.Join(a.dir, "tools")
	os.MkdirAll(tools, 0o755)
	logf := func(f string, v ...any) { fmt.Printf(f+"\n", v...) }
	a.mu.Lock()
	upd := a.updateXMRig
	a.mu.Unlock()
	if upd {
		a.miner.Stop() // the running copy must stop before it can be replaced
		if _, err := fetch.Install(tools, fetch.XMRig, logf); err != nil {
			logf("XMRig update failed, keeping the old version: %v", err)
		}
		a.mu.Lock()
		a.updateXMRig = false
		a.mu.Unlock()
	}
	path, err := fetch.Ensure(tools, fetch.XMRig, logf)
	if err != nil {
		a.mu.Lock()
		a.lastErr = err.Error()
		if errors.Is(err, fetch.ErrAntivirus) {
			a.avUntil = time.Now().Add(antivirusRetry)
		}
		a.mu.Unlock()
		return
	}
	a.miner.Stop()
	a.miner.Start(path, xmrig.Args(target, c.Name, threads, apiPort, a.tok), filepath.Dir(path))
	a.mu.Lock()
	a.target, a.threads, a.lastErr = target, threads, ""
	a.mu.Unlock()
}

// maybeCheckUpdate looks for a newer official XMRig once a day and, if there
// is one, restarts the miner on it.
func (a *Agent) maybeCheckUpdate() {
	if a.store.Get().NoUpdateCheck {
		return
	}
	a.mu.Lock()
	due := time.Since(a.lastUpdate) > 24*time.Hour
	if due {
		a.lastUpdate = time.Now()
	}
	a.mu.Unlock()
	if !due {
		return
	}
	go func() {
		tools := filepath.Join(a.dir, "tools")
		have := fetch.Installed(tools, fetch.XMRig)
		latest, err := fetch.Latest(fetch.XMRig)
		if have == "" || err != nil || latest == have {
			return
		}
		a.mu.Lock()
		a.updateXMRig, a.target = true, "" // target "" makes apply restart the miner
		a.mu.Unlock()
		a.apply()
	}()
}

// antivirusRetry is how long a worker waits before downloading XMRig again
// after an antivirus removed it (Resume retries straight away).
const antivirusRetry = 15 * time.Minute

// SetPaused pauses or resumes mining on this machine only.
func (a *Agent) SetPaused(p bool) {
	a.mu.Lock()
	a.localPause = p
	if !p {
		a.avUntil = time.Time{} // Resume: the user may have allowed it; try now
	}
	a.mu.Unlock()
	a.apply()
}

// Pair joins a host using a pairing code from its dashboard.
func (a *Agent) Pair(hostAddr string, fleetPort int, code, name string) error {
	hostAddr = strings.TrimSpace(hostAddr)
	if err := validHost(hostAddr); err != nil {
		return err
	}
	if fleetPort == 0 {
		fleetPort = 18991
	}
	if name = strings.TrimSpace(name); name == "" {
		name = a.store.Get().Worker.Name
	}
	body, _ := json.Marshal(map[string]string{"code": code, "name": name})
	url := fmt.Sprintf("http://%s/fleet/pair", net.JoinHostPort(hostAddr, strconv.Itoa(fleetPort)))
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Post(url, "application/json", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("can't reach the host at %s (is Averion P2Pool running there, and is the firewall allowing it?)", hostAddr)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		var b [200]byte
		n, _ := resp.Body.Read(b[:])
		return errors.New(strings.TrimSpace(string(b[:n])))
	}
	var r struct {
		FleetToken string `json:"fleet_token"`
		FleetPort  int    `json:"fleet_port"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&r); err != nil || len(r.FleetToken) < 16 || r.FleetPort <= 0 || r.FleetPort > 65535 {
		return errors.New("unexpected answer from the host")
	}
	err = a.store.Update(func(c *config.Config) {
		c.Worker.HostAddr, c.Worker.FleetPort, c.Worker.FleetToken, c.Worker.Name = hostAddr, r.FleetPort, r.FleetToken, name
	})
	if err != nil {
		return err
	}
	a.mu.Lock()
	a.target = ""
	a.mu.Unlock()
	go a.tick()
	return nil
}

// Status is shown by the worker's local page and its menu bar / tray icon.
type Status struct {
	Version   string      `json:"version"`
	OS        string      `json:"os"`
	Name      string      `json:"name"`
	Host      string      `json:"host"`
	Paired    bool        `json:"paired"`
	HostOK    bool        `json:"host_ok"`
	Waiting   string      `json:"waiting,omitempty"`
	Error     string      `json:"error,omitempty"`
	Mining    bool        `json:"mining"`
	Paused    bool        `json:"paused"`
	Rules     rules.Rules `json:"rules"`
	OnBattery bool        `json:"on_battery"`
	IdleSecs  int         `json:"idle_secs"`
	Stats     xmrig.Stats `json:"stats"`
	Log       []string    `json:"log"`
}

func (a *Agent) Status() Status {
	c := a.store.Get().Worker
	ps := a.miner.Status(100)
	a.mu.Lock()
	defer a.mu.Unlock()
	return Status{
		Version: Version, OS: runtime.GOOS, Name: c.Name, Host: c.HostAddr, Paired: Validate(c) == nil,
		HostOK: a.hostOK, Waiting: a.waiting, Error: a.lastErr,
		Mining: ps.State == proc.Running, Paused: a.localPause, Rules: a.policy,
		OnBattery: a.machine.OnBattery, IdleSecs: a.machine.IdleSecs,
		Stats: a.stats, Log: ps.Log,
	}
}
