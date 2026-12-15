//go:build windows

package proc

import (
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

func hideWindow(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}

// A windowless child on Windows cannot be sent Ctrl+C. The host asks monerod
// to exit over RPC first (see host.stopNode); for P2Pool and XMRig an
// immediate stop is harmless, so interrupt does nothing and Stop kills the
// process when StopTimeout runs out.
func interrupt(c *exec.Cmd) {}
