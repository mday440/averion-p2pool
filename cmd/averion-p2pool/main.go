// Averion P2Pool: run one P2Pool node and point all of your computers at it.
//
//	averion-p2pool host     run the node + P2Pool and open the fleet dashboard
//	averion-p2pool worker   mine into a host from this computer
//	averion-p2pool pair     join a host from the terminal (for headless machines)
//	averion-p2pool status   show this worker's status in the terminal
//	averion-p2pool version
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/mday440/averion-p2pool/internal/config"
	"github.com/mday440/averion-p2pool/internal/host"
	"github.com/mday440/averion-p2pool/internal/proc"
	"github.com/mday440/averion-p2pool/internal/tray"
	"github.com/mday440/averion-p2pool/internal/web"
	"github.com/mday440/averion-p2pool/internal/worker"
)

var version = "dev"

func main() {
	host.Version, worker.Version = version, version
	mode := "host"
	args := os.Args[1:]
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		mode, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet(mode, flag.ExitOnError)
	noBrowser := fs.Bool("no-browser", false, "don't open the dashboard in a web browser")
	autostart := fs.Bool("autostart", false, "host: start mining right away if settings are complete")
	pairHost := fs.String("host", "", "pair: the host computer's address (found automatically if left out)")
	pairPort := fs.Int("port", 18991, "pair: the host's fleet port")
	pairCode := fs.String("code", "", "pair: the pairing code from the host dashboard, like AV-XXXX-XXXX")
	pairName := fs.String("name", "", "pair: a name for this computer (default: its host name)")
	fs.Parse(args)
	if mode == "host" || mode == "worker" {
		if dd, err := config.DataDir(); err == nil {
			// End programs a crashed earlier run left behind, then record ours.
			proc.SetPIDDir(filepath.Join(dd, "run", mode))
			if ended := proc.CleanupOrphans(filepath.Join(dd, "tools")); len(ended) > 0 {
				fmt.Println("ended leftover programs from an earlier run:", ended)
			}
		}
	}

	var err error
	switch mode {
	case "host":
		err = runHost(*noBrowser, *autostart)
	case "worker":
		err = runWorker(*noBrowser)
	case "pair":
		err = runPair(*pairHost, *pairPort, *pairCode, *pairName)
	case "status":
		err = runStatus()
	case "version", "--version":
		fmt.Println("averion-p2pool", version)
	default:
		fmt.Fprintln(os.Stderr, "usage: averion-p2pool [host|worker|pair|status|version] [options]  (averion-p2pool pair -h for pairing options)")
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		if tray.Supported {
			tray.Alert("Averion P2Pool", err.Error())
		}
		os.Exit(1)
	}
}

func banner(role, url string) {
	fmt.Printf("Averion P2Pool %s (%s)\nDashboard: %s\nKeep this window open while mining. Close it or press Ctrl+C to stop.\n\n", version, role, url)
}

func runHost(noBrowser, autostart bool) error {
	store, err := config.Open()
	if err != nil {
		return err
	}
	c := store.Get().Host
	url := fmt.Sprintf("http://127.0.0.1:%d/", c.DashboardPort)

	dash, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(c.DashboardPort))
	if err != nil {
		if alreadyRunning(url) {
			fmt.Println("Averion P2Pool host is already running; opening the dashboard.")
			openBrowser(url)
			return nil
		}
		return fmt.Errorf("dashboard port %d is busy: %w", c.DashboardPort, err)
	}
	fleet, err := net.Listen("tcp", ":"+strconv.Itoa(c.FleetPort))
	if err != nil {
		return fmt.Errorf("fleet port %d is busy: %w", c.FleetPort, err)
	}
	h, err := host.New(store)
	if err != nil {
		return err
	}
	go serve(dash, h.DashboardHandler())
	go serve(fleet, h.FleetHandler())
	go h.WatchUpdates()
	go func() {
		if err := h.ServeDiscovery(); err != nil {
			fmt.Println("note: workers can't find this host automatically:", err)
		}
	}()
	banner("host", url)
	if !noBrowser {
		openBrowser(url)
	}
	if autostart && host.ValidateSettings(c) == nil {
		if err := h.Start(); err != nil {
			fmt.Println("autostart:", err)
		}
	}
	if tray.Supported {
		return runHostTray(h, url)
	}
	waitForSignal()
	fmt.Println("Stopping…")
	h.Stop()
	return nil
}

// hostSummary is refreshed in the background so the tray never waits on the
// node or miners.
type hostSummary struct {
	phase    string
	fleet    float64
	machines int
}

func runHostTray(h *host.Host, url string) error {
	var mu sync.Mutex
	sum := hostSummary{phase: "idle"}
	go func() {
		for {
			st := h.State(0)
			n := 0
			for _, w := range st.Workers {
				if time.Since(w.LastSeen) < 90*time.Second {
					n++
				}
			}
			mu.Lock()
			sum = hostSummary{st.Phase, st.Fleet, n}
			mu.Unlock()
			time.Sleep(5 * time.Second)
		}
	}()
	get := func() hostSummary { mu.Lock(); defer mu.Unlock(); return sum }
	status := func(s hostSummary) string {
		switch s.phase {
		case "running":
			return fmt.Sprintf("Mining · %s · %d other machine(s)", formatHashrate(s.fleet), s.machines)
		case "installing":
			return "Starting…"
		case "error":
			return "Error: open the dashboard"
		}
		return "Stopped"
	}
	return tray.Run(tray.Menu{
		Tooltip: func() string { return "Averion P2Pool host: " + status(get()) },
		OnOpen:  func() { openBrowser(url) },
		Items: func() []tray.Item {
			s := get()
			items := []tray.Item{
				{Label: status(s), Disabled: true},
				{Label: "-"},
				{Label: "Open dashboard", OnClick: func() { openBrowser(url) }},
			}
			if s.phase == "running" || s.phase == "installing" {
				items = append(items, tray.Item{Label: "Stop mining", OnClick: h.Stop})
			} else {
				items = append(items, tray.Item{Label: "Start mining", OnClick: func() {
					if err := h.Start(); err != nil {
						openBrowser(url) // settings incomplete: show the dashboard
					}
				}})
			}
			return items
		},
		QuitText: "Stop mining and quit",
		OnQuit:   h.Stop,
	})
}

func formatHashrate(h float64) string {
	switch {
	case h >= 1e6:
		return fmt.Sprintf("%.2f MH/s", h/1e6)
	case h >= 1e3:
		return fmt.Sprintf("%.2f kH/s", h/1e3)
	}
	return fmt.Sprintf("%.0f H/s", h)
}

func runWorker(noBrowser bool) error {
	store, err := config.Open()
	if err != nil {
		return err
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/", worker.LocalPort)
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(worker.LocalPort))
	if err != nil {
		if alreadyRunning(url) {
			fmt.Println("Averion P2Pool worker is already running; opening its page.")
			openBrowser(url)
			return nil
		}
		return err
	}
	a, err := worker.New(store)
	if err != nil {
		return err
	}
	go serve(ln, a.Handler())
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() { a.Run(stop); close(done) }()
	banner("worker", url)
	if !noBrowser && worker.Validate(store.Get().Worker) != nil {
		openBrowser(url) // first run: show the setup page
	}
	if tray.Supported {
		err := tray.Run(tray.Menu{
			Tooltip: func() string { return "Averion P2Pool worker: " + workerStatus(a.Status()) },
			OnOpen:  func() { openBrowser(url) },
			Items: func() []tray.Item {
				st := a.Status()
				items := []tray.Item{
					{Label: workerStatus(st), Disabled: true},
					{Label: "-"},
					{Label: "Open worker page", OnClick: func() { openBrowser(url) }},
				}
				if st.Paused {
					items = append(items, tray.Item{Label: "Resume mining", OnClick: func() { a.SetPaused(false) }})
				} else {
					items = append(items, tray.Item{Label: "Pause on this computer", OnClick: func() { a.SetPaused(true) }})
				}
				return items
			},
			QuitText: "Stop mining and quit",
			OnQuit: func() {
				close(stop)
				<-done
			},
		})
		return err
	}
	waitForSignal()
	fmt.Println("Stopping…")
	close(stop)
	<-done
	return nil
}

// runPair joins a host from the terminal, for machines without a browser.
func runPair(hostAddr string, port int, code, name string) error {
	if code == "" {
		return fmt.Errorf("give the pairing code from the host dashboard: averion-p2pool pair --code AV-XXXX-XXXX")
	}
	if hostAddr == "" {
		found := worker.Discover(2 * time.Second)
		switch len(found) {
		case 0:
			return fmt.Errorf("no host found on this network; give its address with --host 192.168.x.x")
		case 1:
			hostAddr, port = found[0].Addr, found[0].FleetPort
			fmt.Printf("Found host %s at %s\n", found[0].Name, hostAddr)
		default:
			fmt.Println("Several hosts found; choose one with --host:")
			for _, f := range found {
				fmt.Printf("  %s  %s\n", f.Addr, f.Name)
			}
			return fmt.Errorf("more than one host")
		}
	}
	store, err := config.Open()
	if err != nil {
		return err
	}
	a, err := worker.New(store)
	if err != nil {
		return err
	}
	if err := a.Pair(hostAddr, port, code, name); err != nil {
		return err
	}
	fmt.Println("Paired. If the worker is already running as a service, restart it:")
	fmt.Println("  sudo systemctl restart averion-worker")
	return nil
}

// runStatus prints the running worker's status.
func runStatus() error {
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Get(fmt.Sprintf("http://127.0.0.1:%d/api/status", worker.LocalPort))
	if err != nil {
		return fmt.Errorf("the worker isn't running on this computer")
	}
	defer resp.Body.Close()
	var s worker.Status
	if err := json.NewDecoder(resp.Body).Decode(&s); err != nil {
		return err
	}
	fmt.Printf("Averion P2Pool worker %s\n", s.Version)
	fmt.Printf("  Name:      %s\n  Host:      %s\n  Status:    %s\n", s.Name, s.Host, workerStatus(s))
	if s.Error != "" {
		fmt.Printf("  Problem:   %s\n", s.Error)
	}
	fmt.Printf("  Hashrate:  %s\n  Shares:    %d accepted of %d\n", formatHashrate(s.Stats.Hashrate), s.Stats.SharesGood, s.Stats.SharesTotal)
	return nil
}

func workerStatus(s worker.Status) string {
	switch {
	case !s.Paired:
		return "Not paired: open the worker page"
	case s.Mining:
		return "Mining · " + formatHashrate(s.Stats.Hashrate)
	case s.Paused:
		return "Paused on this computer"
	case s.Waiting != "":
		return "Waiting: " + s.Waiting
	}
	return "Waiting for the host"
}

func serve(ln net.Listener, h http.Handler) {
	srv := web.NewServer(h)
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Println("server:", err)
	}
}

func waitForSignal() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
}

func alreadyRunning(url string) bool {
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Get(url)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == 200
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}
