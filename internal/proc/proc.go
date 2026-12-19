// Package proc runs and supervises an external program: start, stop, restart
// after a crash, and keep its recent output for the dashboard.
package proc

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

type State string

const (
	Stopped  State = "stopped"
	Starting State = "starting"
	Running  State = "running"
	Crashed  State = "crashed"
)

// Proc supervises one program. Safe for concurrent use.
type Proc struct {
	Name string
	// StopTimeout is how long Stop waits before killing (default 15s).
	StopTimeout time.Duration
	// GiveUpAfter, if set, stops restarting after this many exits in a row
	// that each came within 30 seconds of starting (for example when an
	// antivirus kills the program every time). GaveUp then reports true.
	GiveUpAfter int
	// KeepStdinOpen gives the program an input that stays open but never
	// sends anything. monerod on Windows reads typed commands and exits as
	// soon as its input ends, and has no option to turn that off.
	KeepStdinOpen bool
	// OnLine, if set, is called with each line the program prints (without
	// color codes). It must not block for long.
	OnLine func(string)

	mu       sync.Mutex
	path     string
	args     []string
	dir      string
	cmd      *exec.Cmd
	state    State
	want     bool // should be running
	lines    []string
	restarts int
	started  time.Time
	done     chan struct{}
	gen      int
	quick    int  // exits in a row within 30 s of starting
	gaveUp   bool // stopped retrying after GiveUpAfter quick exits
}

const maxLines = 300

// testHookAfterStart lets tests act in the gap between a program starting
// and the supervisor recording it.
var testHookAfterStart func(*Proc)

func New(name string) *Proc { return &Proc{Name: name, state: Stopped} }

// Start runs path with args (in dir). It is restarted automatically if it exits
// unexpectedly, with a growing delay, until Stop is called.
func (p *Proc) Start(path string, args []string, dir string) {
	p.mu.Lock()
	p.path, p.args, p.dir = path, args, dir
	already := p.want
	p.want = true
	p.restarts, p.quick, p.gaveUp = 0, 0, false
	if !already {
		p.gen++
	}
	gen := p.gen
	p.mu.Unlock()
	if !already {
		go p.loop(gen)
	}
}

// Running reports whether the program should be running.
func (p *Proc) Wanted() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.want
}

// Stop ends the program and waits up to StopTimeout for it to exit.
func (p *Proc) Stop() {
	p.mu.Lock()
	p.want = false
	cmd, done := p.cmd, p.done
	p.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return
	}
	interrupt(cmd)
	t := p.StopTimeout
	if t == 0 {
		t = 15 * time.Second
	}
	select {
	case <-done:
	case <-time.After(t):
		cmd.Process.Kill()
		<-done
	}
}

func (p *Proc) loop(gen int) {
	delay := 2 * time.Second
	for {
		p.mu.Lock()
		if !p.want || p.gen != gen {
			if p.gen == gen {
				p.state = Stopped
			}
			p.mu.Unlock()
			return
		}
		cmd := exec.Command(p.path, p.args...)
		cmd.Dir = p.dir
		// After the program exits, don't wait more than this for its output
		// to close: a helper process it left behind could hold it open forever.
		cmd.WaitDelay = 2 * time.Second
		prepare(cmd)
		pr, pw := io.Pipe()
		cmd.Stdout, cmd.Stderr = pw, pw
		var stdinW *os.File
		if p.KeepStdinOpen {
			if r, w, perr := os.Pipe(); perr == nil {
				cmd.Stdin, stdinW = r, w
			}
		}
		p.state = Starting
		p.mu.Unlock()

		go p.capture(pr)
		err := cmd.Start()
		if r, ok := cmd.Stdin.(*os.File); ok && stdinW != nil {
			r.Close() // the child has its own copy; we keep only the write end
		}
		if err == nil && testHookAfterStart != nil {
			testHookAfterStart(p)
		}
		p.mu.Lock()
		if err != nil {
			if stdinW != nil {
				stdinW.Close()
			}
			p.addLocked("[averion] could not start: " + err.Error())
			p.state = Crashed
			p.mu.Unlock()
			pw.Close()
		} else {
			bindToParent(cmd) // ends with this app, even if the app crashes
			recordPID(p.Name, cmd.Process.Pid)
			p.cmd, p.done = cmd, make(chan struct{})
			p.state, p.started = Running, time.Now()
			p.addLocked("[averion] started " + p.Name)
			done := p.done
			if !p.want || p.gen != gen {
				// Stop was called while the program was launching: it saw no
				// process to stop, so stop it here.
				cmd.Process.Kill()
			}
			p.mu.Unlock()
			err = cmd.Wait()
			if stdinW != nil {
				stdinW.Close()
			}
			clearPID(p.Name)
			pw.Close()
			close(done)
			p.mu.Lock()
			p.cmd = nil
			if !p.want || p.gen != gen {
				p.state = Stopped
				p.addLocked("[averion] stopped " + p.Name)
				p.mu.Unlock()
				return
			}
			msg := "exited"
			if err != nil {
				msg = err.Error()
			}
			if time.Since(p.started) < 30*time.Second {
				p.quick++
			} else {
				p.quick = 0
			}
			if p.GiveUpAfter > 0 && p.quick >= p.GiveUpAfter {
				p.addLocked(fmt.Sprintf("[averion] %s %s; it stopped right after starting %d times in a row, so not retrying", p.Name, msg, p.quick))
				p.state, p.want, p.gaveUp = Crashed, false, true
				p.mu.Unlock()
				return
			}
			p.addLocked("[averion] " + p.Name + " " + msg + "; restarting")
			p.state = Crashed
			if time.Since(p.started) > 5*time.Minute {
				delay = 2 * time.Second
			}
			p.mu.Unlock()
		}
		p.mu.Lock()
		p.restarts++
		p.mu.Unlock()
		time.Sleep(delay)
		if delay < time.Minute {
			delay *= 2
		}
	}
}

func (p *Proc) capture(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := stripANSI(sc.Text())
		p.mu.Lock()
		p.addLocked(line)
		p.mu.Unlock()
		if p.OnLine != nil {
			p.OnLine(line)
		}
	}
	// A line longer than the buffer stops the scanner. Keep draining so the
	// program never blocks writing to a full pipe.
	io.Copy(io.Discard, r)
}

func (p *Proc) addLocked(s string) {
	p.lines = append(p.lines, time.Now().Format("15:04:05 ")+s)
	if len(p.lines) > maxLines {
		p.lines = p.lines[len(p.lines)-maxLines:]
	}
}

// Status is a snapshot for the dashboard.
type Status struct {
	Name     string   `json:"name"`
	State    State    `json:"state"`
	Uptime   int64    `json:"uptime_s"`
	Restarts int      `json:"restarts"`
	Log      []string `json:"log,omitempty"`
}

func (p *Proc) Status(withLog int) Status {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := Status{Name: p.Name, State: p.state, Restarts: p.restarts}
	if p.state == Running {
		s.Uptime = int64(time.Since(p.started).Seconds())
	}
	if withLog > 0 {
		n := len(p.lines)
		if n > withLog {
			n = withLog
		}
		s.Log = append([]string{}, p.lines[len(p.lines)-n:]...)
	}
	return s
}

// LastOutput returns the program's most recent output line (not Averion's own notes).
// GaveUp reports whether the program was stopped after repeated quick exits.
func (p *Proc) GaveUp() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.gaveUp
}

func (p *Proc) LastOutput() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := len(p.lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(p.lines[i])
		if len(l) > 9 {
			l = strings.TrimSpace(l[9:]) // drop our "15:04:05 " time
		}
		if l != "" && !strings.HasPrefix(l, "[averion]") {
			return l
		}
	}
	return ""
}

func stripANSI(s string) string {
	if !strings.Contains(s, "\x1b[") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && (s[j] < '@' || s[j] > '~') {
				j++
			}
			i = j
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
