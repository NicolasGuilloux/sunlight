//go:build linux && x11integration

package display

import (
	"log/slog"
	"testing"
	"time"
)

// The XFIXES requests work on a real X server (Xvfb :99 -noreset &;
// DISPLAY=:99; without -noreset Xvfb resets when the last client leaves):
// hidden after idle, hidden again at ready (show and hide in one batch),
// shown at the end; and hidden at ready before idle.
func TestX11HideIdleCursor(t *testing.T) {
	CursorPoll = 20 * time.Millisecond
	for _, readyAfter := range []time.Duration{150 * time.Millisecond, 10 * time.Millisecond} {
		stop, ready := make(chan struct{}), make(chan struct{})
		done := make(chan error, 1)
		go func() { done <- HideIdleCursor(50*time.Millisecond, stop, ready, slog.Default()) }()
		time.Sleep(readyAfter)
		close(ready)
		time.Sleep(100 * time.Millisecond)
		close(stop)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}
