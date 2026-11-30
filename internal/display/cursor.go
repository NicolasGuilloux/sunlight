package display

import "time"

// CursorJitter is how far (in pixels, on each axis) the pointer may move
// and still count as idle: a stream client can send motion events that do
// not move it, which keeps KWin's hidecursor effect from ever hiding it
// (Mewenn, 2026-11-30: the arrow stayed in the stream for 40 s).
const CursorJitter = 2

// idleCursor decides when to hide and show the cursor from the pointer
// position, sampled over time. It never looks at input events.
type idleCursor struct {
	idle     time.Duration
	x, y     int
	known    bool
	lastMove time.Time
	hidden   bool
}

// cursorAction is what step asks for.
type cursorAction int

const (
	cursorKeep cursorAction = iota
	cursorHide
	cursorShow
)

// step takes the pointer position at now.
func (c *idleCursor) step(x, y int, now time.Time) cursorAction {
	moved := !c.known || abs(x-c.x) > CursorJitter || abs(y-c.y) > CursorJitter
	if moved {
		c.x, c.y, c.known, c.lastMove = x, y, true, now
		if c.hidden {
			c.hidden = false
			return cursorShow
		}
		return cursorKeep
	}
	if !c.hidden && now.Sub(c.lastMove) >= c.idle {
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
