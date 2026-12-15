//go:build windows

package tray

import (
	_ "embed"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const Supported = true

//go:embed icon.ico
var iconICO []byte

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	pRegisterClassExW       = user32.NewProc("RegisterClassExW")
	pCreateWindowExW        = user32.NewProc("CreateWindowExW")
	pDefWindowProcW         = user32.NewProc("DefWindowProcW")
	pGetMessageW            = user32.NewProc("GetMessageW")
	pTranslateMessage       = user32.NewProc("TranslateMessage")
	pDispatchMessageW       = user32.NewProc("DispatchMessageW")
	pPostMessageW           = user32.NewProc("PostMessageW")
	pPostQuitMessage        = user32.NewProc("PostQuitMessage")
	pDestroyWindow          = user32.NewProc("DestroyWindow")
	pCreatePopupMenu        = user32.NewProc("CreatePopupMenu")
	pAppendMenuW            = user32.NewProc("AppendMenuW")
	pTrackPopupMenu         = user32.NewProc("TrackPopupMenu")
	pDestroyMenu            = user32.NewProc("DestroyMenu")
	pGetCursorPos           = user32.NewProc("GetCursorPos")
	pSetForegroundWindow    = user32.NewProc("SetForegroundWindow")
	pLoadImageW             = user32.NewProc("LoadImageW")
	pRegisterWindowMessageW = user32.NewProc("RegisterWindowMessageW")
	pMessageBoxW            = user32.NewProc("MessageBoxW")
	pShellNotifyIconW       = shell32.NewProc("Shell_NotifyIconW")
	pGetModuleHandleW       = kernel32.NewProc("GetModuleHandleW")
)

const (
	wmDestroy         = 0x0002
	wmClose           = 0x0010
	wmQueryEndSession = 0x0011
	wmEndSession      = 0x0016
	wmCommand         = 0x0111
	wmLButtonUp       = 0x0202
	wmRButtonUp       = 0x0205
	wmApp             = 0x8000
	wmTrayCallback    = wmApp + 1
	wmRefreshTip      = wmApp + 2
	nimAdd            = 0
	nimModify         = 1
	nimDelete         = 2
	nifMessage        = 1
	nifIcon           = 2
	nifTip            = 4
	mfString          = 0
	mfGrayed          = 1
	mfSeparator       = 0x800
	tpmReturnCmd      = 0x100
	tpmNoNotify       = 0x80
	tpmRightButton    = 2
	imageIcon         = 1
	lrLoadFromFile    = 0x10
	lrDefaultSize     = 0x40
	mbOK              = 0
	mbIconInformation = 0x40
	mbSetForeground   = 0x10000
	hwndMessage       = ^uintptr(2) // (HWND)-3
	quitID            = 1
	firstItemID       = 100
)

type wndClassEx struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type msg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      struct{ x, y int32 }
	private uint32
}

type notifyIconData struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         [16]byte
	hBalloonIcon     uintptr
}

type state struct {
	m            Menu
	hwnd         uintptr
	icon         uintptr
	taskbarMsg   uint32
	quitOnce     sync.Once
	itemHandlers []func()
}

var cur *state

// Run shows the icon and blocks until the user chooses Quit or Windows signs
// out. It must be called once.
func Run(m Menu) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	s := &state{m: m}
	cur = s

	hinst, _, _ := pGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString("AverionP2PoolTray")
	wc := wndClassEx{
		lpfnWndProc:   syscall.NewCallback(wndProc),
		hInstance:     hinst,
		lpszClassName: className,
	}
	wc.cbSize = uint32(unsafe.Sizeof(wc))
	if r, _, err := pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		return err
	}
	// A hidden top-level window (not message-only) so Windows sends it
	// sign-out notifications and the TaskbarCreated broadcast.
	s.hwnd, _, _ = pCreateWindowExW.Call(0, uintptr(unsafe.Pointer(className)), 0, 0, 0, 0, 0, 0, 0, 0, hinst, 0)
	if s.hwnd == 0 {
		return syscall.GetLastError()
	}
	tb, _ := syscall.UTF16PtrFromString("TaskbarCreated")
	r, _, _ := pRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(tb)))
	s.taskbarMsg = uint32(r)
	s.icon = loadIcon()
	s.notify(nimAdd)

	go func() { // keep the tooltip current
		for range time.Tick(5 * time.Second) {
			pPostMessageW.Call(s.hwnd, wmRefreshTip, 0, 0)
		}
	}()

	var m2 msg
	for {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m2)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m2)))
		pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m2)))
	}
	s.quit()
	return nil
}

func loadIcon() uintptr {
	dir, _ := os.UserCacheDir()
	p := filepath.Join(dir, "AverionP2Pool", "icon.ico")
	os.MkdirAll(filepath.Dir(p), 0o755)
	if b, err := os.ReadFile(p); err != nil || len(b) != len(iconICO) {
		os.WriteFile(p, iconICO, 0o644)
	}
	ptr, _ := syscall.UTF16PtrFromString(p)
	h, _, _ := pLoadImageW.Call(0, uintptr(unsafe.Pointer(ptr)), imageIcon, 0, 0, lrLoadFromFile|lrDefaultSize)
	return h
}

func (s *state) notify(op uintptr) {
	var nid notifyIconData
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = s.hwnd
	nid.uID = 1
	nid.uFlags = nifMessage | nifIcon | nifTip
	nid.uCallbackMessage = wmTrayCallback
	nid.hIcon = s.icon
	tip := "Averion P2Pool"
	if s.m.Tooltip != nil {
		tip = s.m.Tooltip()
	}
	u, _ := syscall.UTF16FromString(tip)
	if len(u) > len(nid.szTip) {
		u = append(u[:len(nid.szTip)-1], 0)
	}
	copy(nid.szTip[:], u)
	pShellNotifyIconW.Call(op, uintptr(unsafe.Pointer(&nid)))
}

func (s *state) showMenu() {
	h, _, _ := pCreatePopupMenu.Call()
	defer pDestroyMenu.Call(h)
	s.itemHandlers = nil
	var items []Item
	if s.m.Items != nil {
		items = s.m.Items()
	}
	for i, it := range items {
		if it.Label == "-" {
			pAppendMenuW.Call(h, mfSeparator, 0, 0)
			continue
		}
		flags := uintptr(mfString)
		if it.Disabled {
			flags |= mfGrayed
		}
		l, _ := syscall.UTF16PtrFromString(it.Label)
		pAppendMenuW.Call(h, flags, uintptr(firstItemID+i), uintptr(unsafe.Pointer(l)))
	}
	for len(s.itemHandlers) < len(items) {
		s.itemHandlers = append(s.itemHandlers, items[len(s.itemHandlers)].OnClick)
	}
	pAppendMenuW.Call(h, mfSeparator, 0, 0)
	qt := s.m.QuitText
	if qt == "" {
		qt = "Quit"
	}
	q, _ := syscall.UTF16PtrFromString(qt)
	pAppendMenuW.Call(h, mfString, quitID, uintptr(unsafe.Pointer(q)))

	var pt struct{ x, y int32 }
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	pSetForegroundWindow.Call(s.hwnd) // so the menu closes when clicking elsewhere
	id, _, _ := pTrackPopupMenu.Call(h, tpmReturnCmd|tpmNoNotify|tpmRightButton, uintptr(pt.x), uintptr(pt.y), 0, s.hwnd, 0)
	switch {
	case id == quitID:
		pPostMessageW.Call(s.hwnd, wmClose, 0, 0)
	case id >= firstItemID && int(id-firstItemID) < len(s.itemHandlers):
		if fn := s.itemHandlers[id-firstItemID]; fn != nil {
			go fn()
		}
	}
}

func (s *state) quit() {
	s.quitOnce.Do(func() {
		s.notify(nimDelete)
		if s.m.OnQuit != nil {
			s.m.OnQuit()
		}
	})
}

func wndProc(hwnd, message, wParam, lParam uintptr) uintptr {
	s := cur
	switch uint32(message) {
	case wmTrayCallback:
		switch uint32(lParam) {
		case wmRButtonUp:
			s.showMenu()
		case wmLButtonUp:
			if s.m.OnOpen != nil {
				go s.m.OnOpen()
			}
		}
		return 0
	case wmRefreshTip:
		s.notify(nimModify)
		return 0
	case wmQueryEndSession:
		return 1
	case wmEndSession:
		if wParam != 0 {
			s.quit() // stop miners and save the node before Windows signs out
		}
		return 0
	case wmClose:
		pDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		pPostQuitMessage.Call(0)
		return 0
	}
	if s != nil && s.taskbarMsg != 0 && uint32(message) == s.taskbarMsg {
		s.notify(nimAdd) // Explorer restarted: put the icon back
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, message, wParam, lParam)
	return r
}

// Alert shows a message box (used for startup errors, since there is no console).
func Alert(title, text string) {
	t, _ := syscall.UTF16PtrFromString(title)
	m, _ := syscall.UTF16PtrFromString(text)
	pMessageBoxW.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), mbOK|mbIconInformation|mbSetForeground)
}
