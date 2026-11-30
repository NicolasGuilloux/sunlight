package display

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// sysInput is where the kernel lists the input devices; tests replace it
// and devInput.
var sysInput, devInput = "/sys/class/input", "/dev/input"

// pointerDevice finds an evdev pointer the runner may write to: relative X
// and Y, writable (the input group). A mouse by name wins. On
// steam-headless only Sunshine's virtual devices are there
// ("libvirtualhid Mouse"). "" when none.
func pointerDevice() string {
	entries, err := os.ReadDir(sysInput)
	if err != nil {
		return ""
	}
	best, bestMouse := "", false
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "event") {
			continue
		}
		dir := filepath.Join(sysInput, e.Name(), "device")
		if !relXY(filepath.Join(dir, "capabilities", "rel")) {
			continue
		}
		dev := filepath.Join(devInput, e.Name())
		if unix.Access(dev, unix.W_OK) != nil {
			continue
		}
		name, _ := os.ReadFile(filepath.Join(dir, "name"))
		mouse := strings.Contains(strings.ToLower(string(name)), "mouse")
		if best == "" || mouse && !bestMouse {
			best, bestMouse = dev, mouse
		}
	}
	return best
}

// relXY reads a capabilities bitmap (hex words, the last one has bit 0):
// REL_X is bit 0, REL_Y bit 1.
func relXY(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return false
	}
	low, err := strconv.ParseUint(f[len(f)-1], 16, 64)
	return err == nil && low&3 == 3
}

// inputEvent is struct input_event.
type inputEvent struct {
	Time  unix.Timeval
	Type  uint16
	Code  uint16
	Value int32
}

const (
	evSyn = 0
	evRel = 2
	relX  = 0
)

// nudgePointer writes a 1 px relative motion and its return to dev: KWin
// then gives the pointer to the surface under it (a game window that
// appeared under a still pointer gets no enter before a motion; seen on
// Mewenn, 2026-11-30) and Xwayland learns its real position. Net zero, no
// button, nothing else.
func nudgePointer(dev string) error {
	f, err := os.OpenFile(dev, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	write := func(evs ...inputEvent) error {
		buf := make([]byte, 0, len(evs)*int(unsafe.Sizeof(inputEvent{})))
		for _, ev := range evs {
			buf, _ = binary.Append(buf, binary.NativeEndian, ev)
		}
		_, err := f.Write(buf)
		return err
	}
	if err := write(inputEvent{Type: evRel, Code: relX, Value: 1}, inputEvent{Type: evSyn}); err != nil {
		return fmt.Errorf("nudge %s: %w", dev, err)
	}
	time.Sleep(15 * time.Millisecond) // two motions, not one null event
	if err := write(inputEvent{Type: evRel, Code: relX, Value: -1}, inputEvent{Type: evSyn}); err != nil {
		return fmt.Errorf("nudge %s: %w", dev, err)
	}
	return nil
}
