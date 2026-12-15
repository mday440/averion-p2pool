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
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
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
	dir, err := config.Dir()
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
	h.pool.StopTimeout = 5 * time.Second
	h.miner.StopTimeout = 5 * time.Second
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
		if c.RemoteHost == "" {
			return errors.New("enter the remote node's address")
		}
	default:
		return errors.New("node mode must be local or remote")
	}
	return nil
}

// Start installs anything missing and starts the services. It returns at once;
// progress shows on the dashboard.
func (h *Host) Start() error {
	c := h.store.Get().Host
	if err := ValidateSettings(c); err != nil {
		return err
	}
	h.mu.Lock()
	if h.phase == "installing" {
		h.mu.Unlock()
		return errors.New("already starting")
	}
	h.phase, h.running = "installing", true
	h.mu.Unlock()
	go func() {
		if err := h.start(c); err != nil {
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

func (h *Host) start(c config.Host) error {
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
	}

	rpcHost, rpcPort, zmqPort := "127.0.0.1", 18081, 18083
	if c.NodeMode == "local" {
		data := filepath.Join(h.dir, "monero")
		os.MkdirAll(data, 0o755)
		args := []string{
			"--data-dir", data,
			"--non-interactive",
			"--rpc-bind-ip", "127.0.0.1", "--rpc-bind-port", "18081",
			"--zmq-pub", "tcp://127.0.0.1:18083",
			"--disable-dns-checkpoints", "--enable-dns-blocklist",
			"--out-peers", "32", "--in-peers", "64",
		}
		if c.Prune {
			args = append(args, "--prune-blockchain", "--sync-pruned-blocks")
		}
		h.node.Start(paths[fetch.Monerod], args, data)
	} else {
		rpcHost, rpcPort, zmqPort = c.RemoteHost, c.RemoteRPC, c.RemoteZMQ
	}

	pdata := filepath.Join(h.dir, "p2pool")
	os.MkdirAll(filepath.Join(pdata, "api"), 0o755)
	pargs := []string{
		"--wallet", c.Wallet,
		"--host", rpcHost,
		"--rpc-port", strconv.Itoa(rpcPort),
		"--zmq-port", strconv.Itoa(zmqPort),
		"--stratum", "0.0.0.0:" + strconv.Itoa(c.StratumPort),
		"--data-api", filepath.Join(pdata, "api"),
		"--local-api",
		"--no-color",
	}
	if c.Sidechain == "mini" {
		pargs = append(pargs, "--mini")
	} else if c.Sidechain == "nano" {
		pargs = append(pargs, "--nano")
	}
	h.pool.Start(paths[fetch.P2Pool], pargs, pdata)

	if c.MineOnHost {
		name, _ := os.Hostname()
		h.miner.Start(paths[fetch.XMRig],
			xmrig.Args("127.0.0.1:"+strconv.Itoa(c.StratumPort), name+"-host", c.HostThreads, c.DashboardPort+10, h.minerTok),
			filepath.Dir(paths[fetch.XMRig]))
	}
	h.logf("services started (sidechain: %s, node: %s)", c.Sidechain, c.NodeMode)
	return nil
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
	resp, err := cl.Post(fmt.Sprintf("http://%s:%d/json_rpc", host, port), "application/json", bytes.NewReader(body))
	if err != nil {
		return NodeInfo{}
	}
	defer resp.Body.Close()
	var r struct {
		Result NodeInfo `json:"result"`
	}
	if json.NewDecoder(resp.Body).Decode(&r) != nil {
		return NodeInfo{}
	}
	r.Result.OK = true
	return r.Result
}

func (h *Host) poolStats() json.RawMessage {
	b, err := os.ReadFile(filepath.Join(h.dir, "p2pool", "api", "local", "stratum"))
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
	Phase    string          `json:"phase"`
	Error    string          `json:"error,omitempty"`
	Settings config.Host     `json:"settings"`
	Node     NodeInfo        `json:"node"`
	Services []proc.Status   `json:"services"`
	Pool     json.RawMessage `json:"pool,omitempty"`
	HostRig  *xmrig.Stats    `json:"host_rig,omitempty"`
	Workers  []Worker        `json:"workers"`
	Fleet    float64         `json:"fleet_hashrate"`
	Events   []string        `json:"events"`
}

func (h *Host) State(logLines int) State {
	c := h.store.Get().Host
	s := State{Version: Version, Settings: c}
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
	return s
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
