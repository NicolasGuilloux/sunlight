//go:build !linux && !windows

package main

import (
	"errors"
	"fmt"
	"runtime"
)

func installService(exe string, serveArgs []string, print bool) error {
	if print {
		fmt.Print(systemdUnit(exe, serveArgs))
		return nil
	}
	return errors.New("service install is supported on Linux (systemd) and Windows only, not " + runtime.GOOS)
}

func uninstallService() error { return errors.New("not supported on " + runtime.GOOS) }
func serviceStatus() error    { return errors.New("not supported on " + runtime.GOOS) }
