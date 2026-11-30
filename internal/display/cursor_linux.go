package display

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xfixes"
	"github.com/jezek/xgb/xproto"
)

// CursorPoll is how often HideIdleCursor samples the pointer, and
// NudgeEvery the shortest time between two nudges.
var CursorPoll, NudgeEvery = 250 * time.Millisecond, 2 * time.Second

// nudgeSettle lets KWin and Xwayland handle a nudge before the pointer is
// read again.
const nudgeSettle = 100 * time.Millisecond

// HideIdleCursor hides the X cursor (XFixes, on the whole screen) once the
// pointer has not moved for idle (counted from the call: a pointer left
// still before it is idle), and shows it again when it moves, until stop
// is closed. A receive on ready (the game is on screen) hides it at once
// when it has not moved; the hide is sent again then, and when the window
// under the pointer changes. On a rootless Xwayland (KWin on
// steam-headless) it hides the cursor over X windows: games through
// Proton, SDL2 or Unity, and the Steam client. KWin gives no pointer focus
// to a window that appears under a still pointer, so the hide would not
// reach the cursor it draws: at the start, at ready and on a window change
// the pointer is nudged first (nudgePointer, a net-zero motion through a
// writable evdev pointer, at most every NudgeEvery). The X server shows the cursor again when the connection
// closes, so a killed runner leaves nothing hidden.
func HideIdleCursor(idle time.Duration, stop, ready <-chan struct{}, log *slog.Logger) error {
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
	apply := func(a cursorAction) error {
		switch a {
		case cursorHide:
			return xfixes.HideCursorChecked(c, root).Check()
		case cursorShow:
			return xfixes.ShowCursorChecked(c, root).Check()
		case cursorReassert:
			// One batch: the server handles both before it flushes to
			// the compositor, so no frame shows the cursor.
			xfixes.ShowCursor(c, root)
			return xfixes.HideCursorChecked(c, root).Check()
		}
		return nil
	}
	query := func() (*xproto.QueryPointerReply, error) {
		p, err := xproto.QueryPointer(c, root).Reply()
		if err != nil {
			return nil, fmt.Errorf("query pointer: %w", err)
		}
		return p, nil
	}
	dev := pointerDevice()
	if dev == "" {
		log.Info("no writable pointer device: a still pointer may stay shown over a new window")
	}
	var lastNudge time.Time
	// refresh nudges the pointer and takes where Xwayland then sees it.
	refresh := func(now time.Time) error {
		if dev == "" || now.Sub(lastNudge) < NudgeEvery {
			return nil
		}
		lastNudge = now
		if err := nudgePointer(dev); err != nil {
			log.Info("cannot nudge the pointer", "err", err)
			dev = ""
			return nil
		}
		time.Sleep(nudgeSettle)
		p, err := query()
		if err != nil {
			return err
		}
		ic.rebase(int(p.RootX), int(p.RootY), uint32(p.Child))
		return nil
	}
	sample := func(now time.Time) error {
		p, err := query()
		if err != nil {
			return err
		}
		a := ic.step(int(p.RootX), int(p.RootY), uint32(p.Child), now)
		if a == cursorReassert { // a new window under a still pointer
			if err := refresh(now); err != nil {
				return err
			}
		}
		return apply(a)
	}
	if err := sample(time.Now()); err != nil {
		return err
	}
	if err := refresh(time.Now()); err != nil {
		return err
	}
	tick := time.NewTicker(CursorPoll)
	defer tick.Stop()
	for {
		var err error
		select {
		case <-stop:
			return nil
		case <-ready:
			ready = nil
			now := time.Now()
			if a := ic.ready(now); a != cursorKeep {
				if err = refresh(now); err == nil {
					err = apply(a)
				}
			}
		case now := <-tick.C:
			err = sample(now)
		}
		if err != nil {
			return fmt.Errorf("XFIXES: %w", err)
		}
	}
}
