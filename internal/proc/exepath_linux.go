//go:build linux

package proc

import (
	"os"
	"strconv"
)

func exePath(pid int) string {
	p, _ := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
	return p
}
