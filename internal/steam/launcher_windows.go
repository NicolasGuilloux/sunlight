package steam

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// newExecLauncher runs steam.exe (registry SteamExe, else <root>\steam.exe).
// When the client already runs, the new process forwards the URI and exits.
func newExecLauncher(cfg LauncherConfig) *execLauncher {
	cmd := cfg.SteamCmd
	if cmd == "" {
		cmd = steamExe(cfg.Root)
	}
	return &execLauncher{argv: []string{cmd}, log: cfg.Log}
}

func (e *execLauncher) available() bool {
	if _, err := os.Stat(e.argv[0]); err == nil {
		return true
	}
	_, err := exec.LookPath(e.argv[0])
	return err == nil
}

const createNewProcessGroup = 0x00000200
const detachedProcess = 0x00000008

func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewProcessGroup | detachedProcess}
}

func shellCommand(s string) *exec.Cmd { return exec.Command("cmd.exe", "/C", s) }

// pipeLauncher is Linux-only; on Windows the URI goes through steam.exe.
type pipeLauncher struct{}

func newPipeLauncher(LauncherConfig) (*pipeLauncher, error) {
	return nil, errors.New("pipe mode is only supported on Linux")
}
func (p *pipeLauncher) Name() string                       { return "pipe" }
func (p *pipeLauncher) available() bool                    { return false }
func (p *pipeLauncher) Open(context.Context, string) error { return ErrNoLauncher }

// defaultClientCmd is the client command written in launch plans.
func defaultClientCmd(root string) string { return steamExe(root) }
