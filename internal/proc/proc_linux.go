//go:build linux

package proc

import (
	"os/exec"
	"syscall"
)

// On Linux the kernel ends the child if this app dies (Pdeathsig).
func prepare(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL} }

func bindToParent(*exec.Cmd) {}
