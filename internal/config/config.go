// Package config loads and saves Averion P2Pool settings as JSON in the
// user's config directory.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"

	"github.com/mday440/averion-p2pool/internal/rules"
)

// Host settings, used on the machine that runs the node and P2Pool.
type Host struct {
	Wallet      string `json:"wallet"`
	Sidechain   string `json:"sidechain"`   // "mini" (default), "nano" or "main"
	NodeMode    string `json:"node_mode"`   // "local" (run monerod) or "remote"
	RemoteHost  string `json:"remote_host"` // when NodeMode == "remote"
	RemoteRPC   int    `json:"remote_rpc"`
	RemoteZMQ   int    `json:"remote_zmq"`
	Prune       bool   `json:"prune"`
	MineOnHost  bool   `json:"mine_on_host"` // also run xmrig on the host itself
	HostThreads int    `json:"host_threads"` // 0 = let xmrig decide

	StratumPort   int    `json:"stratum_port"`   // P2Pool stratum, workers mine here
	DashboardPort int    `json:"dashboard_port"` // local-only dashboard
	FleetPort     int    `json:"fleet_port"`     // worker check-in API
	FleetToken    string `json:"fleet_token"`

	// Fleet rules, set on the dashboard. Machines without their own rules
	// use DefaultRules.
	DefaultRules rules.Rules            `json:"default_rules"`
	MachineRules map[string]rules.Rules `json:"machine_rules,omitempty"`
}

// Worker settings, used on every other machine.
type Worker struct {
	Name       string `json:"name"`
	HostAddr   string `json:"host_addr"` // LAN or VPN address of the host, no port
	FleetPort  int    `json:"fleet_port"`
	FleetToken string `json:"fleet_token"`
	Threads    int    `json:"threads"` // 0 = let xmrig decide
}

type Config struct {
	Host   Host   `json:"host"`
	Worker Worker `json:"worker"`
	// NoUpdateCheck turns off the automatic checks for new Monero, P2Pool
	// and XMRig releases (set "no_update_check": true in config.json).
	NoUpdateCheck bool `json:"no_update_check,omitempty"`
}

func Defaults() Config {
	name, _ := os.Hostname()
	return Config{
		Host: Host{
			Sidechain:     "mini",
			NodeMode:      "local",
			RemoteRPC:     18081,
			RemoteZMQ:     18083,
			Prune:         true,
			MineOnHost:    true,
			StratumPort:   3333,
			DashboardPort: 18990,
			FleetPort:     18991,
		},
		Worker: Worker{Name: name, FleetPort: 18991},
	}
}

// Dir is where config, logs and downloaded tools live.
func Dir() (string, error) {
	if d := os.Getenv("AVERION_P2POOL_HOME"); d != "" {
		return d, os.MkdirAll(d, 0o700)
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	d := filepath.Join(base, "AverionP2Pool")
	return d, os.MkdirAll(d, 0o700)
}

// DataDir is where large files live: the blockchain, P2Pool data and the
// downloaded programs. On Windows that's %LocalAppData%, never the roaming
// profile (which some networks copy to a server at every sign-in).
func DataDir() (string, error) {
	if d := os.Getenv("AVERION_P2POOL_HOME"); d != "" {
		return d, os.MkdirAll(d, 0o700)
	}
	if runtime.GOOS == "windows" {
		if base := os.Getenv("LOCALAPPDATA"); base != "" {
			d := filepath.Join(base, "AverionP2Pool")
			return d, os.MkdirAll(d, 0o700)
		}
	}
	return Dir()
}

type Store struct {
	mu   sync.Mutex
	path string
	cfg  Config
}

func Open() (*Store, error) {
	d, err := Dir()
	if err != nil {
		return nil, err
	}
	s := &Store{path: filepath.Join(d, "config.json"), cfg: Defaults()}
	b, err := os.ReadFile(s.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(b, &s.cfg); err != nil {
			return nil, err
		}
	}
	if s.cfg.Host.FleetToken == "" {
		s.cfg.Host.FleetToken = NewToken()
		if err := s.saveLocked(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *Store) Get() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

func (s *Store) Update(fn func(*Config)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.cfg)
	return s.saveLocked()
}

func (s *Store) saveLocked() error {
	b, err := json.MarshalIndent(s.cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// NewToken returns a random fleet token (shared secret between host and workers).
func NewToken() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

var hostnameRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$`)

// ValidHost accepts an IP address or a plain host name (letters, digits,
// dots and dashes), so it can't smuggle a path, port or other URL parts.
func ValidHost(h string) error {
	h = strings.TrimSpace(h)
	switch {
	case h == "":
		return errors.New("enter an address")
	case net.ParseIP(h) != nil:
		return nil
	case len(h) <= 253 && hostnameRe.MatchString(h):
		return nil
	}
	return errors.New("enter just an IP address or host name (no http://, port or slashes)")
}
