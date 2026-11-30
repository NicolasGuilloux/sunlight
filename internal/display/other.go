//go:build !linux && !windows

package display

func open() (Display, error) { return nil, ErrNoDisplay }
