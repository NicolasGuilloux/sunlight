//go:build linux && x11integration

package display

import (
	"testing"
	"time"
)

// The XFIXES requests work on a real X server (Xvfb :99 &; DISPLAY=:99):
// the cursor is hidden after idle and shown again at the end.
func TestX11HideIdleCursor(t *testing.T) {
	CursorPoll = 20 * time.Millisecond
	stop := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- HideIdleCursor(50*time.Millisecond, stop) }()
	time.Sleep(300 * time.Millisecond)
	close(stop)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
