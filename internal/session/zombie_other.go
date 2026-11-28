//go:build !linux && !windows

package session

import "syscall"

// groupOnlyZombies: only Linux needs it (see zombie_linux.go); elsewhere
// the service manager reaps orphans.
func groupOnlyZombies(int) bool { return false }

func processGone(pid int) bool { return syscall.Kill(pid, 0) != nil }
