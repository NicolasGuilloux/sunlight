package session

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

const (
	createNewProcessGroup = 0x00000200
	detachedProcess       = 0x00000008
	createNoWindow        = 0x08000000
)

// ownGroup is a no-op: taskkill /T already reaches the child processes.
func ownGroup(cmd *exec.Cmd) {}

func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewProcessGroup | detachedProcess}
}

// terminateProcess uses taskkill: without /F it sends WM_CLOSE to the
// process windows (the game can save and quit), /T includes child processes.
func terminateProcess(p *os.Process, force bool) {
	taskkill([]int{p.Pid}, force)
	if force {
		p.Kill()
	}
}

func taskkill(pids []int, force bool) {
	args := []string{"/T"}
	if force {
		args = append(args, "/F")
	}
	for _, pid := range pids {
		args = append(args, "/PID", strconv.Itoa(pid))
	}
	cmd := exec.Command("taskkill", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	_ = cmd.Run()
}

// groupAlive reports whether process pid still runs.
func groupAlive(pid int) bool {
	const processQueryLimitedInformation = 0x1000
	const stillActive = 259
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == stillActive
}

// signalGroup closes process pid and its children (taskkill /T).
func signalGroup(pid int, force bool) { taskkill([]int{pid}, force) }
