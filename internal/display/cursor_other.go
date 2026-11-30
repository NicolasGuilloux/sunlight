//go:build !linux

package display

import (
	"log/slog"
	"time"
)

// HideIdleCursor is X11 only.
func HideIdleCursor(idle time.Duration, stop, ready <-chan struct{}, log *slog.Logger) error {
	return ErrNoDisplay
}
