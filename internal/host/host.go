// Package host runs the fleet host: monerod (or a remote node), P2Pool, an
// optional XMRig on the host itself, the local dashboard and the worker
// check-in API.
package host

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mday440/averion-p2pool/internal/address"
	"github.com/mday440/averion-p2pool/internal/config"
	"github.com/mday440/averion-p2pool/internal/fetch"
	"github.com/mday440/averion-p2pool/internal/proc"
	"github.com/mday440/averion-p2pool/internal/rules"
	"github.com/mday440/averion-p2pool/internal/xmrig"
)

// Version is set at build time.
var Version = "dev"

type Host struct {
	store *config.Store
	dir   string

	node, pool, miner *proc.Proc

	mu       sync.Mutex
	phase    string // idle, installing, running, error
	phaseErr string
	events   []string
	workers  map[string]*Worker
	minerTok string
	running  bool

	pair pairing

	updates []ToolUpdate // newer official releases found by checkUpdates

	ledger *Ledger // payouts P2Pool reported to the wallet
}

// ToolUpdate is a newer official release of an installed program.
type ToolUpdate struct {
	Tool      string `json:"tool"`
	Installed string `json:"installed"`
	Latest    string `json:"latest"`
}

var versionRe = regexp.MustCompile(`v?\d+(\.\d+)+`)

// Ver pulls a version like "v4.9" out of a release file name.
func Ver(name string) string { return versionRe.FindString(name) }

// checkUpdates compares installed programs with the newest official releases.
// Monero and P2Pool need updating before network upgrades, so this runs at
// start and twice a day.
func (h *Host) checkUpdates() {
	tools := filepath.Join(h.dir, "tools")
	var found []ToolUpdate
	for _, t := range []fetch.Tool{fetch.Monerod, fetch.P2Pool, fetch.XMRig} {
		have := fetch.Installed(tools, t)
		if have == "" {
			continue
		}
		latest, err := fetch.Latest(t)
		if err != nil || latest == "" || latest == have {
			continue
		}
		found = append(found, ToolUpdate{Tool: string(t), Installed: Ver(have), Latest: Ver(latest)})
	}
	h.mu.Lock()
	h.updates = found
	h.mu.Unlock()
	for _, u := range found {
		h.logf("update available: %s %s → %s", u.Tool, u.Installed, u.Latest)
	}
}

// WatchUpdates checks for program updates now and every 12 hours.
func (h *Host) WatchUpdates() {
	for {
		if !h.store.Get().NoUpdateCheck {
			h.checkUpdates()
		}
		time.Sleep(12 * time.Hour)
	}
}

// UpdateTools installs the newer releases found by checkUpdates, stopping
// and restarting mining around it if it was running.
func (h *Host) UpdateTools() error {
	h.mu.Lock()
	if h.phase == "installing" {
		h.mu.Unlock()
		return errors.New("busy starting; try again in a moment")
	}
	list := append([]ToolUpdate{}, h.updates...)
	was := h.running
	h.mu.Unlock()
	if len(list) == 0 {
		return errors.New("everything is up to date")
	}
	go func() {
		if was {
			h.Stop()
		}
		h.setPhase("installing", "")
		tools := filepath.Join(h.dir, "tools")
		var failed error
		for _, u := range list {
			if _, err := fetch.Install(tools, fetch.Tool(u.Tool), h.logf); err != nil {
				failed = err
				h.logf("update failed, keeping the old version: %v", err)
			}
		}
		h.setPhase("idle", "")
		h.checkUpdates()
		if failed != nil {
			h.setPhase("error", "update failed: "+failed.Error())
		}
		if was {
			if err := h.Start(); err != nil {
				h.logf("restart after update: %v", err)
			}
		}
	}()
	return nil
}

// Worker is one machine that checks in.
type Worker struct {
	ID       string      `json:"id"`
	Name     string      `json:"name"`
	OS       string      `json:"os"`
	Addr     string      `json:"addr"`
	Version  string      `json:"version"`
	Mining   bool        `json:"mining"`
	Paused   bool        `json:"paused"` // host asked it to stop
	Stats    xmrig.Stats `json:"stats"`
	LastSeen time.Time   `json:"last_seen"`

	OnBattery bool        `json:"on_battery"`
	IdleSecs  int         `json:"idle_secs"` // -1 = can't tell
	Waiting   string      `json:"waiting"`   // why it isn't mining, in plain words
	Rules     rules.Rules `json:"rules"`     // rules in effect
	OwnRules  bool        `json:"own_rules"` // false = using the fleet defaults
}

func New(store *config.Store) (*Host, error) {
	dir, err := config.DataDir()
	if err != nil {
		return nil, err
	}
	h := &Host{
		store:    store,
		dir:      dir,
		node:     proc.New("monerod"),
		pool:     proc.New("p2pool"),
		miner:    proc.New("xmrig"),
		phase:    "idle",
		workers:  map[string]*Worker{},
		minerTok: config.NewToken(),
	}
	h.node.StopTimeout = 90 * time.Second
	h.node.KeepStdinOpen = true
	h.pool.StopTimeout = 5 * time.Second
	h.miner.StopTimeout = 5 * time.Second
	h.miner.GiveUpAfter = 5
	migrateP2PoolFiles(dir)
	h.ledger = openLedger(filepath.Join(dir, "payouts.json"))
	h.pool.OnLine = func(line string) {
		if !strings.Contains(line, "got a payout of") {
			return
		}
		if p, ok := ParsePayout(line, time.Now().UTC()); ok && h.ledger.Add(p) {
			h.logf("payout: %s XMR in Monero block %d", xmrString(p.Atomic), p.Height)
		}
	}
	// Count payouts already in P2Pool's log (from before this ledger existed).
	go h.ledger.ScanLog(filepath.Join(dir, "p2pool", "p2pool.log"))
	return h, nil
}

func (h *Host) logf(f string, a ...any) {
	line := time.Now().Format("15:04:05 ") + fmt.Sprintf(f, a...)
	h.mu.Lock()
	h.events = append(h.events, line)
	if len(h.events) > 200 {
		h.events = h.events[len(h.events)-200:]
	}
	h.mu.Unlock()
	fmt.Println(line)
}

func (h *Host) setPhase(p, e string) {
	h.mu.Lock()
	h.phase, h.phaseErr = p, e
	h.mu.Unlock()
}

// ValidateSettings checks the host settings before starting.
func ValidateSettings(c config.Host) error {
	if err := address.Validate(c.Wallet); err != nil {
		return err
	}
	switch c.Sidechain {
	case "mini", "nano", "main":
	default:
		return errors.New("sidechain must be mini, nano or main")
	}
	switch c.NodeMode {
	case "local":
	case "remote":
		if err := ValidHost(c.RemoteHost); err != nil {
			return fmt.Errorf("remote node address: %w", err)
		}
		if !validPort(c.RemoteRPC) || !validPort(c.RemoteZMQ) {
			return errors.New("remote node ports must be between 1 and 65535")
		}
	default:
		return errors.New("node mode must be local or remote")
	}
	if !validPort(c.StratumPort) {
		return errors.New("stratum port must be between 1 and 65535")
	}
	if c.StratumPort == c.FleetPort || c.StratumPort == c.DashboardPort {
		return errors.New("stratum port can't be the same as the fleet or dashboard port")
	}
	if c.HostThreads < 0 || c.HostThreads > 1024 {
		return errors.New("CPU threads must be 0 (automatic) or a positive number")
	}
	return nil
}

func validPort(p int) bool { return p > 0 && p <= 65535 }

// ValidHost accepts an IP address or a plain host name; see config.ValidHost.
func ValidHost(h string) error { return config.ValidHost(h) }

// Space the node needs, with some room to grow.
const (
	needPrunedGB = 110
	needFullGB   = 260
)

// Start installs anything missing and starts the services. It returns at once;
// progress shows on the dashboard.
func (h *Host) Start() error {
	c := h.store.Get().Host
	if err := ValidateSettings(c); err != nil {
		return err
	}
	h.mu.Lock()
	switch h.phase {
	case "installing":
		h.mu.Unlock()
		return errors.New("already starting")
	case "running":
		h.mu.Unlock()
		return errors.New("already mining; stop first to apply new settings")
	}
	h.phase, h.running = "installing", true
	h.mu.Unlock()
	go func() {
		err := h.start(c)
		if errors.Is(err, errStopped) {
			return // the user pressed Stop during setup
		}
		if err != nil {
			h.logf("error: %v", err)
			h.setPhase("error", err.Error())
			h.Stop()
			h.setPhase("error", err.Error())
			return
		}
		h.setPhase("running", "")
	}()
	return nil
}

var errStopped = errors.New("stopped")

func (h *Host) stillWanted() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.running
}

func (h *Host) start(c config.Host) error {
	if c.NodeMode == "local" {
		if err := h.checkLocalNode(c); err != nil {
			return err
		}
	}
	if err := portFree(c.StratumPort); err != nil {
		return fmt.Errorf("port %d is already in use (is another P2Pool running?). Change the stratum port or stop the other program", c.StratumPort)
	}
	tools := filepath.Join(h.dir, "tools")
	if err := os.MkdirAll(tools, 0o755); err != nil {
		return err
	}
	need := []fetch.Tool{fetch.P2Pool}
	if c.NodeMode == "local" {
		need = append(need, fetch.Monerod)
	}
	if c.MineOnHost {
		need = append(need, fetch.XMRig)
	}
	paths := map[fetch.Tool]string{}
	for _, t := range need {
		p, err := fetch.Ensure(tools, t, h.logf)
		if err != nil {
			return err
		}
		paths[t] = p
		if !h.stillWanted() {
			return errStopped
		}
	}

	rpcHost, rpcPort, zmqPort := "127.0.0.1", 18081, 18083
	if c.NodeMode == "local" {
		data := filepath.Join(h.dir, "monero")
		os.MkdirAll(data, 0o755)
		args := MonerodArgs(data, c.Prune)
		h.node.Start(paths[fetch.Monerod], args, data)
	} else {
		rpcHost, rpcPort, zmqPort = strings.TrimSpace(c.RemoteHost), c.RemoteRPC, c.RemoteZMQ
	}

	pdata := filepath.Join(h.dir, "p2pool")
	os.MkdirAll(filepath.Join(pdata, "api"), 0o755)
	pargs := P2PoolArgs(c, rpcHost, rpcPort, zmqPort, pdata)
	h.pool.Start(paths[fetch.P2Pool], pargs, pdata)

	if c.MineOnHost {
		name, _ := os.Hostname()
		args := xmrig.Args("127.0.0.1:"+strconv.Itoa(c.StratumPort), name+"-host", c.HostThreads, c.DashboardPort+10, h.minerTok)
		go h.startMinerWhenReady(paths[fetch.XMRig], args, c.StratumPort)
	}
	h.logf("services started (sidechain: %s, node: %s)", c.Sidechain, c.NodeMode)
	return nil
}

// poolReady reports whether P2Pool is accepting miners, which it only does
// once the node has finished syncing.
func poolReady(stratumPort int) bool {
	conn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(stratumPort), time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// startMinerWhenReady waits for P2Pool before starting XMRig, instead of
// starting it during the sync (hours with nothing to mine, while antivirus
// tools react to a miner being run over and over).
func (h *Host) startMinerWhenReady(path string, args []string, stratumPort int) {
	logged := false
	for h.stillWanted() {
		if poolReady(stratumPort) {
			h.miner.Start(path, args, filepath.Dir(path))
			h.logf("P2Pool is ready; started mining on this computer")
			return
		}
		if !logged {
			h.logf("waiting for the node to finish syncing before mining")
			logged = true
		}
		time.Sleep(15 * time.Second)
	}
}

// MonerodArgs is the node's command line.
func MonerodArgs(data string, prune bool) []string {
	args := []string{
		"--data-dir", data,
		"--rpc-bind-ip", "127.0.0.1", "--rpc-bind-port", "18081",
		"--zmq-pub", "tcp://127.0.0.1:18083",
		"--disable-dns-checkpoints", "--enable-dns-blocklist",
		"--out-peers", "32", "--in-peers", "64",
	}
	if prune {
		args = append(args, "--prune-blockchain", "--sync-pruned-blocks")
	}
	if runtime.GOOS != "windows" {
		// monerod only has this option on Linux and macOS; on Windows it
		// refuses to start if given it. Its input is empty either way.
		args = append(args, "--non-interactive")
	}
	return args
}

// P2PoolArgs is P2Pool's command line.
func P2PoolArgs(c config.Host, rpcHost string, rpcPort, zmqPort int, data string) []string {
	args := []string{
		"--wallet", c.Wallet,
		"--host", rpcHost,
		"--rpc-port", strconv.Itoa(rpcPort),
		"--zmq-port", strconv.Itoa(zmqPort),
		"--stratum", "0.0.0.0:" + strconv.Itoa(c.StratumPort),
		// P2Pool adds file names straight onto this, so it must end in a separator.
		"--data-dir", strings.TrimRight(data, `/\`) + string(filepath.Separator),
		"--data-api", filepath.Join(data, "api"),
		"--local-api",
		"--no-color",
	}
	switch c.Sidechain {
	case "mini":
		args = append(args, "--mini")
	case "nano":
		args = append(args, "--nano")
	}
	return args
}

// checkLocalNode refuses to start a second node next to one that's already
// running, and checks there's room for the blockchain.
func (h *Host) checkLocalNode(c config.Host) error {
	if nodeInfo(c).OK {
		return errors.New("a Monero node is already running on this computer (port 18081). Choose \"Use a node I already run\" with address 127.0.0.1, or close the other node")
	}
	data := filepath.Join(h.dir, "monero")
	if _, err := os.Stat(filepath.Join(data, "lmdb", "data.mdb")); err == nil {
		return nil // blockchain already here; monerod manages its own growth
	}
	need := uint64(needFullGB)
	if c.Prune {
		need = needPrunedGB
	}
	if free, ok := diskFree(h.dir); ok && free < need<<30 {
		return fmt.Errorf("not enough disk space for the blockchain: %d GB free, about %d GB needed on the drive holding %s", free>>30, need, h.dir)
	}
	return nil
}

func portFree(port int) error {
	ln, err := net.Listen("tcp", ":"+strconv.Itoa(port))
	if err != nil {
		return err
	}
	return ln.Close()
}

// Stop ends every service. monerod is asked to save and exit over RPC first.
func (h *Host) Stop() {
	h.mu.Lock()
	h.running = false
	h.mu.Unlock()
	h.miner.Stop()
	h.pool.Stop()
	if h.node.Wanted() {
		stopNode()
		h.node.Stop()
	}
	h.setPhase("idle", "")
	h.logf("services stopped")
}

func stopNode() {
	c := &http.Client{Timeout: 5 * time.Second}
	resp, err := c.Post("http://127.0.0.1:18081/stop_daemon", "application/json", bytes.NewReader([]byte("{}")))
	if err == nil {
		resp.Body.Close()
	}
}

// NodeInfo is the Monero node's sync state.
type NodeInfo struct {
	Height       int  `json:"height"`
	TargetHeight int  `json:"target_height"`
	Synced       bool `json:"synchronized"`
	OK           bool `json:"ok"`
}

func nodeInfo(c config.Host) NodeInfo {
	host, port := "127.0.0.1", 18081
	if c.NodeMode == "remote" {
		host, port = c.RemoteHost, c.RemoteRPC
	}
	cl := &http.Client{Timeout: 3 * time.Second}
	body := []byte(`{"jsonrpc":"2.0","id":"0","method":"get_info"}`)
	resp, err := cl.Post("http://"+net.JoinHostPort(strings.TrimSpace(host), strconv.Itoa(port))+"/json_rpc", "application/json", bytes.NewReader(body))
	if err != nil {
		return NodeInfo{}
	}
	defer resp.Body.Close()
	var r struct {
		Result NodeInfo `json:"result"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&r) != nil {
		return NodeInfo{}
	}
	r.Result.OK = true
	return r.Result
}

func (h *Host) poolStats() json.RawMessage {
	p := filepath.Join(h.dir, "p2pool", "api", "local", "stratum")
	if st, err := os.Stat(p); err != nil || time.Since(st.ModTime()) > 3*time.Minute || st.Size() > 1<<20 {
		return nil // missing, stale (P2Pool stopped) or unexpectedly large
	}
	b, err := os.ReadFile(p)
	if err != nil || !json.Valid(b) {
		return nil
	}
	return b
}

// checkin records a worker report and tells it whether to mine.
type checkinReq struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	OS        string      `json:"os"`
	Version   string      `json:"version"`
	Mining    bool        `json:"mining"`
	Stats     xmrig.Stats `json:"stats"`
	OnBattery bool        `json:"on_battery"`
	IdleSecs  int         `json:"idle_secs"`
	Waiting   string      `json:"waiting"`
}

type checkinResp struct {
	Mine        bool        `json:"mine"`
	StratumPort int         `json:"stratum_port"`
	Message     string      `json:"message,omitempty"`
	Rules       rules.Rules `json:"rules"`
}

// RulesFor returns the rules in effect for a machine and whether they are its own.
func RulesFor(c config.Host, id string) (rules.Rules, bool) {
	if r, ok := c.MachineRules[id]; ok {
		return r, true
	}
	return c.DefaultRules, false
}

func (h *Host) checkin(addr string, req checkinReq) checkinResp {
	c := h.store.Get().Host
	h.mu.Lock()
	defer h.mu.Unlock()
	w := h.workers[req.ID]
	if w == nil {
		if len(h.workers) >= MaxMachines {
			h.dropOldestLocked()
		}
		w = &Worker{ID: req.ID}
		h.workers[req.ID] = w
	}
	w.Name, w.OS, w.Version, w.Addr = req.Name, req.OS, req.Version, addr
	w.Mining, w.Stats, w.LastSeen = req.Mining, req.Stats, time.Now()
	w.OnBattery, w.IdleSecs, w.Waiting = req.OnBattery, req.IdleSecs, req.Waiting
	w.Rules, w.OwnRules = RulesFor(c, req.ID)
	resp := checkinResp{StratumPort: c.StratumPort, Rules: w.Rules}
	switch {
	case !h.running || h.phase != "running":
		resp.Message = "host is not mining yet"
	case !poolReady(c.StratumPort):
		resp.Message = "the host's Monero node is still syncing"
	case w.Paused:
		resp.Message = "paused from the host dashboard"
	default:
		resp.Mine = true
	}
	return resp
}

// State is everything the dashboard shows.
type State struct {
	Version  string          `json:"version"`
	OS       string          `json:"os"`
	Phase    string          `json:"phase"`
	Error    string          `json:"error,omitempty"`
	Settings config.Host     `json:"settings"`
	Node     NodeInfo        `json:"node"`
	Services []proc.Status   `json:"services"`
	Pool     json.RawMessage `json:"pool,omitempty"`
	HostRig  *xmrig.Stats    `json:"host_rig,omitempty"`
	Workers  []Worker        `json:"workers"`
	Updates  []ToolUpdate    `json:"updates"`
	Fleet    float64         `json:"fleet_hashrate"`
	Events   []string        `json:"events"`
	Earnings Earnings        `json:"earnings"`
}

func (h *Host) State(logLines int) State {
	c := h.store.Get().Host
	s := State{Version: Version, OS: runtime.GOOS, Settings: c}
	s.Services = []proc.Status{h.node.Status(logLines), h.pool.Status(logLines), h.miner.Status(logLines)}
	h.mu.Lock()
	running := h.running
	h.mu.Unlock()
	if running {
		s.Node = nodeInfo(c)
		s.Pool = h.poolStats()
		if c.MineOnHost {
			if st, err := xmrig.Read(c.DashboardPort+10, h.minerTok); err == nil {
				s.HostRig = &st
				s.Fleet += st.Hashrate
			}
		}
	}
	h.mu.Lock()
	s.Phase, s.Error = h.phase, h.phaseErr
	if s.Error == "" && running && h.miner.GaveUp() {
		s.Error = "XMRig stopped right after starting 5 times in a row, so Averion stopped retrying. " +
			"On Windows this almost always means Windows Security is stopping it (alerts named CoinMiner or HashvaultMiner). " +
			"If you chose to mine, allow it (see the steps below), then click Stop and Start mining. Its last message: " + h.miner.LastOutput()
	}
	if s.Error == "" && running {
		// A program that keeps stopping means mining isn't really happening;
		// say so rather than showing "Mining".
		for _, p := range []*proc.Proc{h.node, h.pool, h.miner} {
			if st := p.Status(0); st.Restarts >= 3 && (st.State == proc.Crashed || st.Uptime < 30) {
				s.Error = fmt.Sprintf("%s keeps stopping and restarting (%d times). Its last message: %s. See its tab under Logs.", st.Name, st.Restarts, p.LastOutput())
				break
			}
		}
	}
	if s.Error == "" && running {
		// An antivirus can remove a program after it started; it then can't
		// restart. Explain instead of leaving it failing quietly.
		tools := filepath.Join(h.dir, "tools")
		for _, t := range []fetch.Tool{fetch.XMRig, fetch.P2Pool, fetch.Monerod} {
			if fetch.Removed(tools, t) {
				s.Error = fetch.AntivirusError(tools, t).Error()
				break
			}
		}
	}
	s.Updates = append([]ToolUpdate{}, h.updates...)
	s.Events = append([]string{}, h.events...)
	for _, w := range h.workers {
		cp := *w
		cp.Rules, cp.OwnRules = RulesFor(c, cp.ID)
		if time.Since(cp.LastSeen) > 90*time.Second {
			cp.Mining = false
			cp.Stats = xmrig.Stats{}
		}
		s.Fleet += cp.Stats.Hashrate
		s.Workers = append(s.Workers, cp)
	}
	h.mu.Unlock()
	sort.Slice(s.Workers, func(i, j int) bool { return s.Workers[i].Name < s.Workers[j].Name })
	if h.ledger != nil {
		s.Earnings = earnings(h.ledger, h.dir, c.Wallet, s.Fleet, running, time.Now())
	}
	return s
}

// MaxMachines caps how many machines the host keeps track of.
const MaxMachines = 256

// dropOldestLocked forgets the machine that checked in longest ago.
func (h *Host) dropOldestLocked() {
	var oldest *Worker
	for _, w := range h.workers {
		if oldest == nil || w.LastSeen.Before(oldest.LastSeen) {
			oldest = w
		}
	}
	if oldest != nil {
		delete(h.workers, oldest.ID)
	}
}

func (h *Host) setPaused(id string, paused bool) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	w := h.workers[id]
	if w == nil {
		return false
	}
	w.Paused = paused
	return true
}

func (h *Host) forget(id string) {
	h.mu.Lock()
	delete(h.workers, id)
	h.mu.Unlock()
}

func tokenOK(got, want string) bool {
	return want != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}
