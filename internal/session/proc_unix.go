//go:build !windows

package session

import (
	"os"
	"os/exec"
	"syscall"
)

// detach puts the child in its own session so it outlives the runner and
// does not get the signals Sunshine sends to the runner's process group.
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

// ownGroup puts the game in its own process group, so a stop reaches the
// processes it starts (an AppImage runtime, a shell wrapper, an emulator
// frontend), not only the first one.
func ownGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
}

// terminateProcess signals the process group of p (p leads it, see ownGroup
// and detach), falling back to p alone.
func terminateProcess(p *os.Process, force bool) {
	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}
	if err := syscall.Kill(-p.Pid, sig); err != nil {
		p.Signal(sig)
	}
}

// groupAlive reports whether the process group led by pid still exists.
func groupAlive(pid int) bool {
	return syscall.Kill(-pid, 0) == nil && !groupOnlyZombies(pid)
}

// signalGroup asks the process group led by pid to quit, or kills it.
func signalGroup(pid int, force bool) {
	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}
	syscall.Kill(-pid, sig)
}
