//go:build !linux && !windows

package sunshine

import (
	"errors"
	"runtime"
)

func platformSockets() (socketTable, error) {
	return socketTable{}, errors.New("socket table not implemented on " + runtime.GOOS)
}
