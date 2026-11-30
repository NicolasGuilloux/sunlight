package session

import (
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32                = windows.NewLazySystemDLL("user32.dll")
	procGetWindowRect     = user32.NewProc("GetWindowRect")
	procGetWindowTextW    = user32.NewProc("GetWindowTextW")
	procIsIconic          = user32.NewProc("IsIconic")
	procMonitorFromWindow = user32.NewProc("MonitorFromWindow")
	procGetMonitorInfoW   = user32.NewProc("GetMonitorInfoW")
)

const monitorDefaultToNearest = 2

type winRect struct{ Left, Top, Right, Bottom int32 }

func (r winRect) rect() rect {
	return rect{int(r.Left), int(r.Top), int(r.Right - r.Left), int(r.Bottom - r.Top)}
}

type monitorInfo struct {
	Size    uint32
	Monitor winRect
	Work    winRect
	Flags   uint32
}

// winInspector looks at the top-level windows of the interactive desktop
// (the runner runs in the user's session, started by Sunshine). A window
// belongs to the game when one of the game's processes owns it, or when
// its title matches the plan's WindowTitle. It is full screen when it is
// the foreground window and covers its monitor (exclusive or borderless
// full screen).
type winInspector struct{}

func newPlatformInspector() (WindowInspector, error) { return winInspector{}, nil }

func (winInspector) Close() error { return nil }

// EnumWindows calls back into Go through a callback created once (Windows
// allows a limited number); the state of the walk is passed in a global.
var (
	enumMu    sync.Mutex
	enumFound []windows.HWND
	enumCB    = windows.NewCallback(func(hwnd windows.HWND, _ uintptr) uintptr {
		enumFound = append(enumFound, hwnd)
		return 1
	})
)

func topWindows() []windows.HWND {
	enumMu.Lock()
	defer enumMu.Unlock()
	enumFound = enumFound[:0]
	windows.EnumWindows(enumCB, nil)
	return append([]windows.HWND(nil), enumFound...)
}

func (winInspector) Inspect(q WindowQuery) (WindowState, error) {
	pids := pidSet(q.PIDs)
	fg := windows.GetForegroundWindow()
	best := WindowNone
	for _, h := range topWindows() {
		if !windows.IsWindowVisible(h) || iconic(h) {
			continue
		}
		var pid uint32
		windows.GetWindowThreadProcessId(h, &pid)
		if !pids[int(pid)] && !titleMatches(windowText(h), q.Title) {
			continue
		}
		var wr winRect
		if r, _, _ := procGetWindowRect.Call(uintptr(h), uintptr(unsafe.Pointer(&wr))); r == 0 {
			continue
		}
		r := wr.rect()
		if h == fg {
			if m, ok := monitorRect(h); ok && r.covers(m) {
				return WindowFullscreen, nil
			}
		}
		if r.bigEnough() {
			best = WindowShown
		}
	}
	return best, nil
}

func iconic(h windows.HWND) bool {
	r, _, _ := procIsIconic.Call(uintptr(h))
	return r != 0
}

func windowText(h windows.HWND) string {
	buf := make([]uint16, 256)
	n, _, _ := procGetWindowTextW.Call(uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return windows.UTF16ToString(buf[:n])
}

func monitorRect(h windows.HWND) (rect, bool) {
	mon, _, _ := procMonitorFromWindow.Call(uintptr(h), monitorDefaultToNearest)
	if mon == 0 {
		return rect{}, false
	}
	mi := monitorInfo{Size: uint32(unsafe.Sizeof(monitorInfo{}))}
	if r, _, _ := procGetMonitorInfoW.Call(mon, uintptr(unsafe.Pointer(&mi))); r == 0 {
		return rect{}, false
	}
	return mi.Monitor.rect(), true
}
