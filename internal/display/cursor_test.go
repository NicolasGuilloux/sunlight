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
		x, y, ms int
		want     cursorAction
	}{
		{100, 100, 0, cursorKeep},   // first sample
		{101, 99, 500, cursorKeep},  // jitter: idle since 0
		{100, 100, 999, cursorKeep}, // not yet
		{102, 98, 1000, cursorHide}, // idle for 1 s, motion events or not
		{100, 100, 5000, cursorKeep},
		{140, 100, 5100, cursorShow}, // moved
		{140, 100, 5600, cursorKeep},
		{140, 100, 6100, cursorHide},
		{140, 104, 6200, cursorShow}, // past the jitter on one axis
	} {
		if got := c.step(s.x, s.y, at(s.ms)); got != s.want {
			t.Errorf("step %d (%d,%d at %d ms): %v, want %v", i, s.x, s.y, s.ms, got, s.want)
		}
	}
}
