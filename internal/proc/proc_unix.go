//go:build !windows

package proc

import (
	"os"
	"os/exec"
)

func hideWindow(*exec.Cmd) {}

func interrupt(c *exec.Cmd) { c.Process.Signal(os.Interrupt) }
