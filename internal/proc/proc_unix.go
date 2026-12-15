//go:build !windows

package proc

import (
	"os"
	"os/exec"
)

func interrupt(c *exec.Cmd) { c.Process.Signal(os.Interrupt) }
