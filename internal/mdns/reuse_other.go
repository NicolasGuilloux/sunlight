//go:build !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly && !windows

package mdns

import "syscall"

// reuseControl does nothing where port sharing is not known to work.
func reuseControl(_, _ string, _ syscall.RawConn) error { return nil }

func isAddrInUse(error) bool { return false }
