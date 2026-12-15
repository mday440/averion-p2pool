//go:build !linux && !darwin

package proc

func exePath(int) string { return "" }
