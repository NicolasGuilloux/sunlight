package display

import "time"

// CursorJitter is how far (in pixels, on each axis) the pointer may move
// and still count as idle: a stream client can send motion events that do
// not move it, which keeps KWin's hidecursor effect from ever hiding it
// (Mewenn, 2026-11-30: the arrow stayed in the stream for 40 s).
const CursorJitter = 2

// idleCursor decides when to hide and show the cursor from the pointer
// position and the window under it, sampled over time. It never looks at
// input events. The pointer counts as idle from the first sample: one left
// still since before the launch is hidden idle after it.
type idleCursor struct {
	idle     time.Duration
	x, y     int
	window   uint32 // top-level window under the pointer
	known    bool
	moved    bool // since the first sample
	lastMove time.Time
	hidden   bool
}

// cursorAction is what step and ready ask for.
type cursorAction int

const (
	cursorKeep cursorAction = iota
	cursorHide
	cursorShow
	// cursorReassert: hidden already, but hide again (show and hide in
	// one batch). A hide sent while the pointer was over a Wayland surface
	// (the desktop, before the game window) is not applied to the game
	// window that appears under a still pointer (Mewenn, 2026-11-30).
	cursorReassert
)

// step takes the pointer position and the window under it at now.
func (c *idleCursor) step(x, y int, window uint32, now time.Time) cursorAction {
	if !c.known {
		c.x, c.y, c.window, c.known, c.lastMove = x, y, window, true, now
		return cursorKeep
	}
	if abs(x-c.x) > CursorJitter || abs(y-c.y) > CursorJitter {
		c.x, c.y, c.window, c.moved, c.lastMove = x, y, window, true, now
		if c.hidden {
			c.hidden = false
			return cursorShow
		}
		return cursorKeep
	}
	newWindow := window != c.window
	c.window = window
	if !c.hidden && now.Sub(c.lastMove) >= c.idle {
		c.hidden = true
		return cursorHide
	}
	if c.hidden && newWindow {
		return cursorReassert
	}
	return cursorKeep
}

// rebase takes the position after a nudge as the new reference without
// counting it as a move: Xwayland's idea of the pointer is stale until
// the pointer enters one of its windows, and the nudge corrects it.
func (c *idleCursor) rebase(x, y int, window uint32) {
	if c.known {
		c.x, c.y, c.window = x, y, window
	}
}

// ready is the game on screen: hide now when the pointer has not moved
// since the first sample (or idle ago), and hide again when hidden.
func (c *idleCursor) ready(now time.Time) cursorAction {
	switch {
	case c.hidden:
		return cursorReassert
	case c.known && (!c.moved || now.Sub(c.lastMove) >= c.idle):
		c.hidden = true
		return cursorHide
	}
	return cursorKeep
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
