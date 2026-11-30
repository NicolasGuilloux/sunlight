//go:build !linux

package display

import "time"

// HideIdleCursor is X11 only.
func HideIdleCursor(idle time.Duration, stop, ready <-chan struct{}) error { return ErrNoDisplay }
