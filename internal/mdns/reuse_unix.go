//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package mdns

import (
	"errors"
	"syscall"

	"golang.org/x/sys/unix"
)

// reuseControl sets SO_REUSEADDR and SO_REUSEPORT, as avahi and
// mDNSResponder do, so the socket can share UDP 5353 with them.
func reuseControl(_, _ string, c syscall.RawConn) error {
	var serr error
	if err := c.Control(func(fd uintptr) {
		if serr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEADDR, 1); serr != nil {
			return
		}
		serr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEPORT, 1)
	}); err != nil {
		return err
	}
	return serr
}

func isAddrInUse(err error) bool { return errors.Is(err, unix.EADDRINUSE) }
