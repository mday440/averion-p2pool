//go:build darwin

package proc

import (
	"os/exec"
	"strconv"
	"strings"
)

func exePath(pid int) string {
	out, err := exec.Command("ps", "-o", "comm=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
