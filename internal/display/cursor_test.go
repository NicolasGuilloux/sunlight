package display

import (
	"testing"
	"time"
)

func TestIdleCursor(t *testing.T) {
	t0 := time.Now()
	at := func(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }
	c := idleCursor{idle: time.Second}
	for i, s := range []struct {
		x, y   int
		window uint32
		ms     int
		want   cursorAction
	}{
		{100, 100, 1, 0, cursorKeep},   // first sample: idle from here
		{101, 99, 1, 500, cursorKeep},  // jitter
		{100, 100, 1, 999, cursorKeep}, // not yet
		{102, 98, 1, 1000, cursorHide}, // idle for 1 s, motion events or not
		{100, 100, 1, 5000, cursorKeep},
		{100, 100, 7, 5200, cursorReassert}, // a new window under the still pointer
		{100, 100, 7, 5400, cursorKeep},
		{140, 100, 7, 5500, cursorShow}, // moved
		{140, 100, 7, 6000, cursorKeep},
		{140, 100, 9, 6500, cursorHide}, // idle again; the window change is part of it
		{140, 104, 9, 6600, cursorShow}, // past the jitter on one axis
	} {
		if got := c.step(s.x, s.y, s.window, at(s.ms)); got != s.want {
			t.Errorf("step %d (%d,%d w%d at %d ms): %v, want %v", i, s.x, s.y, s.window, s.ms, got, s.want)
		}
	}
}

// The game ready before idle: a pointer still since the first sample is
// hidden at once, one that moved waits for idle, a hidden one is hidden
// again.
func TestIdleCursorReady(t *testing.T) {
	t0 := time.Now()
	at := func(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }

	still := idleCursor{idle: 3 * time.Second}
	still.step(10, 10, 1, at(0))
	still.step(10, 10, 1, at(250))
	if a := still.ready(at(500)); a != cursorHide {
		t.Errorf("still pointer at ready: %v", a)
	}
	if a := still.ready(at(600)); a != cursorReassert {
		t.Errorf("hidden pointer at ready: %v", a)
	}

	moved := idleCursor{idle: 3 * time.Second}
	moved.step(10, 10, 1, at(0))
	moved.step(50, 10, 1, at(250))
	if a := moved.ready(at(500)); a != cursorKeep {
		t.Errorf("pointer moved 250 ms before ready: %v", a)
	}
	if a := moved.step(50, 10, 1, at(3250)); a != cursorHide {
		t.Errorf("idle after the move: %v", a)
	}

	var none idleCursor
	if a := none.ready(at(0)); a != cursorKeep {
		t.Errorf("no sample yet: %v", a)
	}
}
