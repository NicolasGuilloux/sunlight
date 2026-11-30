package display

import (
	"fmt"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xfixes"
	"github.com/jezek/xgb/xproto"
)

// CursorPoll is how often HideIdleCursor samples the pointer.
var CursorPoll = 250 * time.Millisecond

// HideIdleCursor hides the X cursor (XFixes, on the whole screen) once the
// pointer has not moved for idle, and shows it again when it moves, until
// stop is closed. On a rootless Xwayland (KWin on steam-headless) it hides
// the cursor over X windows: games through Proton, SDL2 or Unity, and the
// Steam client. The X server shows the cursor again when the connection
// closes, so a killed runner leaves nothing hidden.
func HideIdleCursor(idle time.Duration, stop <-chan struct{}) error {
	name := displayName()
	if name == "" {
		return fmt.Errorf("%w: DISPLAY is not set and no X server socket was found", ErrNoDisplay)
	}
	c, err := xgb.NewConnDisplay(name)
	if err != nil {
		return fmt.Errorf("%w: X display %s: %v", ErrNoDisplay, name, err)
	}
	defer c.Close()
	if err := xfixes.Init(c); err != nil {
		return fmt.Errorf("XFIXES: %w", err)
	}
	// XFIXES needs the version request first; HideCursor came with 4.0.
	v, err := xfixes.QueryVersion(c, 4, 0).Reply()
	if err != nil {
		return fmt.Errorf("XFIXES version: %w", err)
	}
	if v.MajorVersion < 4 {
		return fmt.Errorf("XFIXES %d.%d: no HideCursor", v.MajorVersion, v.MinorVersion)
	}
	root := xproto.Setup(c).DefaultScreen(c).Root
	ic := idleCursor{idle: idle}
	defer func() {
		if ic.hidden {
			xfixes.ShowCursorChecked(c, root).Check()
		}
	}()
	tick := time.NewTicker(CursorPoll)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return nil
		case now := <-tick.C:
			p, err := xproto.QueryPointer(c, root).Reply()
			if err != nil {
				return fmt.Errorf("query pointer: %w", err)
			}
			switch ic.step(int(p.RootX), int(p.RootY), now) {
			case cursorHide:
				err = xfixes.HideCursorChecked(c, root).Check()
			case cursorShow:
				err = xfixes.ShowCursorChecked(c, root).Check()
			}
			if err != nil {
				return fmt.Errorf("XFIXES: %w", err)
			}
		}
	}
}
