package display

import (
	"errors"
	"fmt"
	"image"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/NicolasGuilloux/sunlight/internal/imgmatch"
)

var (
	user32                     = windows.NewLazySystemDLL("user32.dll")
	gdi32                      = windows.NewLazySystemDLL("gdi32.dll")
	procGetWindowRect          = user32.NewProc("GetWindowRect")
	procGetWindowTextW         = user32.NewProc("GetWindowTextW")
	procIsIconic               = user32.NewProc("IsIconic")
	procMonitorFromWindow      = user32.NewProc("MonitorFromWindow")
	procGetMonitorInfoW        = user32.NewProc("GetMonitorInfoW")
	procGetDC                  = user32.NewProc("GetDC")
	procReleaseDC              = user32.NewProc("ReleaseDC")
	procGetSystemMetrics       = user32.NewProc("GetSystemMetrics")
	procCreateCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	procSelectObject           = gdi32.NewProc("SelectObject")
	procBitBlt                 = gdi32.NewProc("BitBlt")
	procGetDIBits              = gdi32.NewProc("GetDIBits")
	procDeleteObject           = gdi32.NewProc("DeleteObject")
	procDeleteDC               = gdi32.NewProc("DeleteDC")
)

const (
	monitorDefaultToNearest = 2
	smCXScreen, smCYScreen  = 0, 1
	srcCopy                 = 0x00CC0020
	captureBlt              = 0x40000000
	dibRGBColors            = 0
)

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

type bitmapInfoHeader struct {
	Size          uint32
	Width, Height int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

// winDisplay looks at the interactive desktop (the runner runs in the
// user's session, started by Sunshine; the server runs as a logon task of
// that user). A window belongs to the game when one of the game's
// processes owns it. It is full screen when it is the foreground window
// and covers its monitor (exclusive or borderless full screen).
type winDisplay struct{}

func open() (Display, error) { return winDisplay{}, nil }

func (winDisplay) Close() error { return nil }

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

func (winDisplay) Windows(q Query) (State, error) {
	m := newMatcher(q)
	if m.empty() {
		return None, nil
	}
	fg := windows.GetForegroundWindow()
	best := None
	for _, h := range topWindows() {
		if !windows.IsWindowVisible(h) || iconic(h) {
			continue
		}
		var pid uint32
		windows.GetWindowThreadProcessId(h, &pid)
		if !m.match(int(pid), func() string { return windowText(h) }) {
			continue
		}
		var wr winRect
		if r, _, _ := procGetWindowRect.Call(uintptr(h), uintptr(unsafe.Pointer(&wr))); r == 0 {
			continue
		}
		r := wr.rect()
		if h == fg {
			if mon, ok := monitorRect(h); ok && r.covers(mon) {
				return Fullscreen, nil
			}
		}
		if r.bigEnough() {
			best = Shown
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

// Capture copies a region of the primary monitor with GDI (BitBlt).
func (winDisplay) Capture(region imgmatch.Region) (image.Image, error) {
	sw, _, _ := procGetSystemMetrics.Call(smCXScreen)
	sh, _, _ := procGetSystemMetrics.Call(smCYScreen)
	if sw == 0 || sh == 0 {
		return nil, errors.New("capture: no screen size")
	}
	r := region.Rect(int(sw), int(sh))
	w, h := r.Dx(), r.Dy()
	screen, _, _ := procGetDC.Call(0)
	if screen == 0 {
		return nil, errors.New("capture: GetDC failed")
	}
	defer procReleaseDC.Call(0, screen)
	mem, _, _ := procCreateCompatibleDC.Call(screen)
	if mem == 0 {
		return nil, errors.New("capture: CreateCompatibleDC failed")
	}
	defer procDeleteDC.Call(mem)
	bmp, _, _ := procCreateCompatibleBitmap.Call(screen, uintptr(w), uintptr(h))
	if bmp == 0 {
		return nil, errors.New("capture: CreateCompatibleBitmap failed")
	}
	defer procDeleteObject.Call(bmp)
	old, _, _ := procSelectObject.Call(mem, bmp)
	defer procSelectObject.Call(mem, old)
	if ok, _, err := procBitBlt.Call(mem, 0, 0, uintptr(w), uintptr(h), screen, uintptr(r.Min.X), uintptr(r.Min.Y), srcCopy|captureBlt); ok == 0 {
		return nil, fmt.Errorf("capture: BitBlt: %v", err)
	}
	hdr := bitmapInfoHeader{Width: int32(w), Height: -int32(h), Planes: 1, BitCount: 32} // top-down rows
	hdr.Size = uint32(unsafe.Sizeof(hdr))
	buf := make([]byte, 4*w*h)
	if n, _, err := procGetDIBits.Call(mem, bmp, 0, uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&hdr)), dibRGBColors); n == 0 {
		return nil, fmt.Errorf("capture: GetDIBits: %v", err)
	}
	return bgrx(buf, w, h, 4*w), nil
}
