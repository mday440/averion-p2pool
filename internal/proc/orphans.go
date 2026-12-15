package proc

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

// pidDir, when set, is where each running child's process ID is recorded so
// that CleanupOrphans can end leftovers after a crash.
var (
	pidMu  sync.Mutex
	pidDir string
)

// SetPIDDir sets where running programs are recorded ("" turns it off).
func SetPIDDir(d string) {
	pidMu.Lock()
	pidDir = d
	pidMu.Unlock()
}

func recordPID(name string, pid int) {
	pidMu.Lock()
	defer pidMu.Unlock()
	if pidDir == "" {
		return
	}
	os.MkdirAll(pidDir, 0o700)
	os.WriteFile(filepath.Join(pidDir, name+".pid"), []byte(strconv.Itoa(pid)), 0o600)
}

func clearPID(name string) {
	pidMu.Lock()
	defer pidMu.Unlock()
	if pidDir == "" {
		return
	}
	os.Remove(filepath.Join(pidDir, name+".pid"))
}

// CleanupOrphans ends programs that a previous, crashed run of this app left
// running. A recorded process is only ended if its program file is inside
// toolsDir, so an unrelated process that reused the ID is never touched.
// Windows does this automatically (job objects), so there it only tidies up.
func CleanupOrphans(toolsDir string) (ended []string) {
	pidMu.Lock()
	dir := pidDir
	pidMu.Unlock()
	if dir == "" {
		return nil
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.pid"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		os.Remove(f)
		if err != nil || runtime.GOOS == "windows" {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil || pid <= 1 || pid == os.Getpid() {
			continue
		}
		exe := exePath(pid)
		if exe == "" || !within(exe, toolsDir) {
			continue
		}
		if p, err := os.FindProcess(pid); err == nil && p.Kill() == nil {
			ended = append(ended, filepath.Base(exe))
		}
	}
	return ended
}

func within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
