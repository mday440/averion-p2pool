// Averion P2Pool: run one P2Pool node and point all of your computers at it.
//
//	averion-p2pool host     run the node + P2Pool and open the fleet dashboard
//	averion-p2pool worker   mine into a host from this computer
//	averion-p2pool version
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/mday440/averion-p2pool/internal/config"
	"github.com/mday440/averion-p2pool/internal/host"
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
	fs.Parse(args)

	var err error
	switch mode {
	case "host":
		err = runHost(*noBrowser, *autostart)
	case "worker":
		err = runWorker(*noBrowser)
	case "version", "--version":
		fmt.Println("averion-p2pool", version)
	default:
		fmt.Fprintln(os.Stderr, "usage: averion-p2pool [host|worker|version] [--no-browser] [--autostart]")
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		if runtime.GOOS == "windows" {
			fmt.Fprintln(os.Stderr, "Press Enter to close.")
			fmt.Scanln()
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
	waitForSignal()
	fmt.Println("Stopping…")
	h.Stop()
	return nil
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
	waitForSignal()
	fmt.Println("Stopping…")
	close(stop)
	<-done
	return nil
}

func serve(ln net.Listener, h http.Handler) {
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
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
