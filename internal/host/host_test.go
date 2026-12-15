package host

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mday440/averion-p2pool/internal/config"
)

const wallet = "44AFFq5kSiGBoZ4NMDwYtN18obc8AemS33DBLWs3H7otXft3XjrpDtQGv7SqSsaBYBb98uNbr2VBBEt7f2wfn3RVGQBEP3A"

func good() config.Host {
	c := config.Defaults().Host
	c.Wallet = wallet
	return c
}

func TestValidateSettings(t *testing.T) {
	if err := ValidateSettings(good()); err != nil {
		t.Fatal(err)
	}
	bad := map[string]func(*config.Host){
		"stratum port 0":         func(c *config.Host) { c.StratumPort = 0 },
		"stratum = fleet port":   func(c *config.Host) { c.StratumPort = c.FleetPort },
		"negative threads":       func(c *config.Host) { c.HostThreads = -1 },
		"remote host with path":  func(c *config.Host) { c.NodeMode, c.RemoteHost = "remote", "evil.example/x?" },
		"remote host with port":  func(c *config.Host) { c.NodeMode, c.RemoteHost = "remote", "node.example:18081" },
		"remote bad rpc port":    func(c *config.Host) { c.NodeMode, c.RemoteHost, c.RemoteRPC = "remote", "10.0.0.2", 70000 },
		"unknown sidechain":      func(c *config.Host) { c.Sidechain = "huge" },
		"subaddress-like wallet": func(c *config.Host) { c.Wallet = "8" + wallet[1:] },
	}
	for name, mod := range bad {
		c := good()
		mod(&c)
		if ValidateSettings(c) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for _, h := range []string{"192.168.1.20", "::1", "fe80::1", "node.example.com", "my-node"} {
		c := good()
		c.NodeMode, c.RemoteHost = "remote", h
		if err := ValidateSettings(c); err != nil {
			t.Errorf("%s rejected: %v", h, err)
		}
	}
}

func TestClipKeepsUTF8(t *testing.T) {
	s := strings.Repeat("é", 40) // 2 bytes each
	got := clip(s, 63)
	if len(got) > 63 || !strings.HasPrefix(s, got) || len(got)%2 != 0 {
		t.Fatalf("clip split a character: %q", got)
	}
}

func TestVer(t *testing.T) {
	for in, want := range map[string]string{
		"p2pool-v4.9-windows-x64.zip":        "v4.9",
		"xmrig-6.22.2-msvc-win64.zip":        "6.22.2",
		"monero-win-x64-v0.18.4.4.zip":       "v0.18.4.4",
		"monero-mac-armv8-v0.18.4.4.tar.bz2": "v0.18.4.4",
	} {
		if got := Ver(in); got != want {
			t.Errorf("Ver(%q) = %q", in, got)
		}
	}
}

func TestMachineCap(t *testing.T) {
	t.Setenv("AVERION_P2POOL_HOME", t.TempDir())
	store, _ := config.Open()
	h, err := New(store)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < MaxMachines+50; i++ {
		h.checkin("10.0.0.1", checkinReq{ID: fmt.Sprintf("machine-%04d", i)})
		time.Sleep(time.Microsecond)
	}
	if n := len(h.State(0).Workers); n != MaxMachines {
		t.Fatalf("tracking %d machines", n)
	}
}
