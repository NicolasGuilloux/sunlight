//go:build windows

package mdns

import (
	"errors"
	"syscall"

	"golang.org/x/sys/windows"
)

// reuseControl sets SO_REUSEADDR, like net.ListenMulticastUDP does on
// Windows (Windows has no SO_REUSEPORT), so the socket shares UDP 5353 with
// the system resolver and other responders.
func reuseControl(_, _ string, c syscall.RawConn) error {
	var serr error
	if err := c.Control(func(fd uintptr) {
		serr = windows.SetsockoptInt(windows.Handle(fd), windows.SOL_SOCKET, windows.SO_REUSEADDR, 1)
	}); err != nil {
		return err
	}
	return serr
}

func isAddrInUse(err error) bool { return errors.Is(err, windows.WSAEADDRINUSE) }
