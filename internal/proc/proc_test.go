//go:build linux

package proc

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

// A program that prints a line longer than the log buffer must not hang.
func TestLongLineDoesNotHang(t *testing.T) {
	p := New("long")
	p.StopTimeout = time.Second
	// sleep only starts once all 3 MB have been written, i.e. once we kept reading.
	p.Start("/bin/sh", []string{"-c", `head -c 3000000 /dev/zero | tr '\0' a; echo; sleep 31.25`}, "")
	waitFor(t, "program to get past the long line", func() bool {
		out, _ := exec.Command("pgrep", "-f", "^sleep 31.25$").Output()
		return len(out) > 0
	})
	// Stopping must not hang even though the shell's "sleep" child keeps
	// the output pipe open.
	start := time.Now()
	p.Stop()
	exec.Command("pkill", "-f", "^sleep 31.25$").Run()
	if d := time.Since(start); d > 8*time.Second {
		t.Fatalf("Stop took %v", d)
	}
}

// Stop called while a program is launching must still end it.
func TestStopDuringStartLeavesNothingRunning(t *testing.T) {
	marker := fmt.Sprintf("averion-test-%d", time.Now().UnixNano())
	p := New("race")
	p.StopTimeout = time.Second
	stopped := make(chan struct{})
	testHookAfterStart = func(p *Proc) {
		testHookAfterStart = nil
		go func() { p.Stop(); close(stopped) }() // Stop runs before the process is recorded
		time.Sleep(200 * time.Millisecond)
	}
	defer func() { testHookAfterStart = nil }()
	p.Start("/bin/sh", []string{"-c", "sleep 60; : " + marker}, "")
	<-stopped
	waitFor(t, "launching program to be ended", func() bool {
		out, _ := exec.Command("pgrep", "-f", marker).Output()
		return len(out) == 0
	})
}

func TestCleanupOrphans(t *testing.T) {
	dir := t.TempDir()
	tools := filepath.Join(dir, "tools")
	os.MkdirAll(tools, 0o755)
	// a copy of sleep inside the tools folder, and one outside it
	inside := filepath.Join(tools, "sleep")
	copyFile(t, "/bin/sleep", inside)
	in := exec.Command(inside, "60")
	out := exec.Command("/bin/sleep", "60")
	in.Start()
	out.Start()
	defer in.Process.Kill()
	defer out.Process.Kill()
	inDone := make(chan struct{})
	go func() { in.Wait(); close(inDone) }()
	go out.Wait()

	SetPIDDir(filepath.Join(dir, "run"))
	defer SetPIDDir("")
	recordPID("inside", in.Process.Pid)
	recordPID("outside", out.Process.Pid)

	ended := CleanupOrphans(tools)
	if len(ended) != 1 || ended[0] != "sleep" {
		t.Fatalf("ended %v", ended)
	}
	select {
	case <-inDone:
	case <-time.After(10 * time.Second):
		t.Fatal("leftover was not ended")
	}
	if !alive(out.Process.Pid) {
		t.Fatal("a process outside the tools folder was ended")
	}
}

func copyFile(t *testing.T, from, to string) {
	r, err := os.Open(from)
	if err != nil {
		t.Skip("no " + from)
	}
	defer r.Close()
	w, _ := os.OpenFile(to, os.O_CREATE|os.O_WRONLY, 0o755)
	io.Copy(w, r)
	w.Close()
}

// A program that exits when its input ends (like monerod on Windows) must
// keep running when KeepStdinOpen is set.
func TestKeepStdinOpen(t *testing.T) {
	for _, keep := range []bool{false, true} {
		p := New(fmt.Sprintf("stdin-%v", keep))
		p.StopTimeout = time.Second
		p.KeepStdinOpen = keep
		p.Start("/bin/sh", []string{"-c", "read x; echo input-ended"}, "")
		time.Sleep(1500 * time.Millisecond)
		ended := strings.Contains(strings.Join(p.Status(100).Log, "\n"), "input-ended")
		p.Stop()
		if keep && ended {
			t.Error("input ended although KeepStdinOpen was set")
		}
		if !keep && !ended {
			t.Error("test program didn't behave as expected without KeepStdinOpen")
		}
	}
}

// A program that's killed right after every start (as an antivirus does)
// must not be restarted forever.
func TestGiveUpAfterQuickExits(t *testing.T) {
	p := New("killed")
	p.GiveUpAfter = 3
	p.Start("/bin/sh", []string{"-c", "exit 1"}, "")
	waitFor(t, "supervisor to give up", p.GaveUp)
	if p.Wanted() {
		t.Fatal("still marked as wanted after giving up")
	}
	if !strings.Contains(strings.Join(p.Status(10).Log, "\n"), "not retrying") {
		t.Fatal("no explanation in the log")
	}
	// Starting again (the user clicks Start) resets it.
	p.Start("/bin/sh", []string{"-c", "sleep 30"}, "")
	time.Sleep(300 * time.Millisecond)
	if p.GaveUp() || !p.Wanted() {
		t.Fatal("Start didn't reset the give-up state")
	}
	p.Stop()
}
