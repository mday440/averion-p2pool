//go:build !windows && !darwin

package sysinfo

import (
	"os"
	"path/filepath"
	"strings"
)

// onBatteryPower is true when a battery exists and no mains supply is online.
func onBatteryPower() bool {
	dirs, _ := filepath.Glob("/sys/class/power_supply/*")
	hasBattery, mainsOnline := false, false
	for _, d := range dirs {
		t, _ := os.ReadFile(filepath.Join(d, "type"))
		switch strings.TrimSpace(string(t)) {
		case "Battery":
			hasBattery = true
		case "Mains":
			if o, _ := os.ReadFile(filepath.Join(d, "online")); strings.TrimSpace(string(o)) == "1" {
				mainsOnline = true
			}
		}
	}
	return hasBattery && !mainsOnline
}

// Linux desktops differ too much to read idle time reliably without extra
// libraries, so it's reported as unknown and the idle-only rule is skipped.
func idleSeconds() int { return -1 }
