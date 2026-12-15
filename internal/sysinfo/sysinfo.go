// Package sysinfo reads battery state and keyboard/mouse idle time, for the
// fleet rules. Anything it can't read is reported as unknown, never guessed.
package sysinfo

// Read returns whether the computer runs on battery, and seconds since the
// last keyboard/mouse input (-1 if this platform can't tell).
func Read() (onBattery bool, idleSecs int) {
	return onBatteryPower(), idleSeconds()
}
