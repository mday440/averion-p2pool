//go:build windows

package sysinfo

import (
	"syscall"
	"unsafe"
)

var (
	kernel32             = syscall.NewLazyDLL("kernel32.dll")
	user32               = syscall.NewLazyDLL("user32.dll")
	procGetPowerStatus   = kernel32.NewProc("GetSystemPowerStatus")
	procGetTickCount     = kernel32.NewProc("GetTickCount")
	procGetLastInputInfo = user32.NewProc("GetLastInputInfo")
)

type systemPowerStatus struct {
	ACLineStatus        byte
	BatteryFlag         byte
	BatteryLifePercent  byte
	SystemStatusFlag    byte
	BatteryLifeTime     uint32
	BatteryFullLifeTime uint32
}

func onBatteryPower() bool {
	var s systemPowerStatus
	r, _, _ := procGetPowerStatus.Call(uintptr(unsafe.Pointer(&s)))
	if r == 0 {
		return false
	}
	// ACLineStatus 0 = offline (battery). BatteryFlag 128 = no battery.
	return s.ACLineStatus == 0 && s.BatteryFlag != 128
}

type lastInputInfo struct {
	cbSize uint32
	dwTime uint32
}

func idleSeconds() int {
	li := lastInputInfo{cbSize: uint32(unsafe.Sizeof(lastInputInfo{}))}
	r, _, _ := procGetLastInputInfo.Call(uintptr(unsafe.Pointer(&li)))
	if r == 0 {
		return -1
	}
	now, _, _ := procGetTickCount.Call()
	return int((uint32(now) - li.dwTime) / 1000)
}
