//go:build live

// Package live tests Averion P2Pool against the real world: the real
// download sites, the real Monero, P2Pool and XMRig releases, and their real
// command lines and stats API. It needs internet access, so it only runs when
// asked for:  go test -tags live ./internal/live/
// GitHub Actions runs it on Windows, macOS and Linux on every change and
// once a day (.github/workflows/live.yml), so changes by the publishers are
// noticed before users hit them.
package live

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mday440/averion-p2pool/internal/config"
	"github.com/mday440/averion-p2pool/internal/fetch"
	"github.com/mday440/averion-p2pool/internal/host"
	"github.com/mday440/averion-p2pool/internal/proc"
	"github.com/mday440/averion-p2pool/internal/xmrig"
)

func install(t *testing.T, tools string, tool fetch.Tool) string {
	t.Helper()
	p, err := fetch.Install(tools, tool, t.Logf)
	if err != nil {
		t.Fatalf("installing %s from the official release: %v", tool, err)
	}
	// The update check must agree with what was just installed, or every
	// user would see a false "update available".
	have := fetch.Installed(tools, tool)
	latest, err := fetch.Latest(tool)
	if err != nil {
		t.Fatalf("%s: checking latest release: %v", tool, err)
	}
	if have != latest {
		t.Fatalf("%s: installed %q but update check says latest is %q", tool, have, latest)
	}
	t.Logf("%s: installed %s", tool, have)
	return p
}

func helpText(t *testing.T, exe string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, _ := exec.CommandContext(ctx, exe, "--help").CombinedOutput() // some exit non-zero after help
	if len(out) < 200 {
		t.Fatalf("%s --help printed too little:\n%s", exe, out)
	}
	return string(out)
}

// requireFlags checks that every --option the app passes is in the help text.
func requireFlags(t *testing.T, name, help string, args []string) {
	t.Helper()
	for _, a := range args {
		if !strings.HasPrefix(a, "--") {
			continue
		}
		if !strings.Contains(help, a) {
			t.Errorf("%s doesn't list option %s, which Averion passes to it", name, a)
		}
	}
}

func TestRealPrograms(t *testing.T) {
	tools := filepath.Join(t.TempDir(), "tools")
	cfg := config.Defaults().Host
	cfg.Wallet = "44AFFq5kSiGBoZ4NMDwYtN18obc8AemS33DBLWs3H7otXft3XjrpDtQGv7SqSsaBYBb98uNbr2VBBEt7f2wfn3RVGQBEP3A"

	t.Run("monerod", func(t *testing.T) {
		exe := install(t, tools, fetch.Monerod)
		requireFlags(t, "monerod", helpText(t, exe), host.MonerodArgs("x", true))

		// Run the real node exactly as the app does and require that it
		// stays up and answers. (On Windows it used to exit at once.)
		data := filepath.Join(t.TempDir(), "monero")
		os.MkdirAll(data, 0o755)
		node := proc.New("monerod")
		node.KeepStdinOpen = true
		node.StopTimeout = 60 * time.Second
		node.Start(exe, host.MonerodArgs(data, true), data)
		defer func() {
			http.Post("http://127.0.0.1:18081/stop_daemon", "application/json", strings.NewReader("{}"))
			node.Stop()
		}()
		var ok bool
		for end := time.Now().Add(90 * time.Second); time.Now().Before(end) && !ok; time.Sleep(2 * time.Second) {
			resp, err := http.Post("http://127.0.0.1:18081/json_rpc", "application/json",
				strings.NewReader(`{"jsonrpc":"2.0","id":"0","method":"get_info"}`))
			if err == nil {
				var r struct {
					Result struct {
						Height int `json:"height"`
					} `json:"result"`
				}
				ok = json.NewDecoder(resp.Body).Decode(&r) == nil && r.Result.Height > 0
				resp.Body.Close()
			}
		}
		if !ok {
			t.Fatalf("monerod didn't stay up and answer get_info. Last output: %s", node.LastOutput())
		}
		time.Sleep(10 * time.Second)
		if st := node.Status(0); st.State != proc.Running || st.Restarts > 0 {
			t.Fatalf("monerod stopped after starting (%s, %d restarts). Last output: %s", st.State, st.Restarts, node.LastOutput())
		}
		t.Log("monerod runs and answers get_info")
	})

	t.Run("p2pool", func(t *testing.T) {
		exe := install(t, tools, fetch.P2Pool)
		help := helpText(t, exe)
		for _, side := range []string{"mini", "nano", "main"} {
			cfg.Sidechain = side
			requireFlags(t, "p2pool", help, host.P2PoolArgs(cfg, "127.0.0.1", 18081, 18083, "x"))
		}
	})

	t.Run("xmrig", func(t *testing.T) {
		exe := install(t, tools, fetch.XMRig)
		args := xmrig.Args("127.0.0.1:9", "averion-ci", 1, 18998, "ci-token-123456")
		requireFlags(t, "xmrig", helpText(t, exe), args)

		// Start the real miner (pointed at a closed port, so it mines
		// nothing) and read its stats the way the app does.
		cmd := exec.Command(exe, args...)
		if err := cmd.Start(); err != nil {
			t.Fatalf("starting xmrig: %v", err)
		}
		defer func() { cmd.Process.Kill(); cmd.Wait() }()
		var st xmrig.Stats
		var err error
		for end := time.Now().Add(45 * time.Second); time.Now().Before(end); time.Sleep(time.Second) {
			if st, err = xmrig.Read(18998, "ci-token-123456"); err == nil && st.CPU != "" {
				break
			}
		}
		if err != nil || st.CPU == "" || st.Threads == 0 {
			t.Fatalf("couldn't read XMRig's stats API the way the app does: %+v, %v", st, err)
		}
		t.Logf("xmrig stats API OK: %s, %d threads", st.CPU, st.Threads)
		if _, err := xmrig.Read(18998, "wrong-token"); err == nil {
			t.Error("XMRig's stats API accepted a wrong token")
		}
	})
}
