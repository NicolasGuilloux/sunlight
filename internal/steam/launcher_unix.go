//go:build !windows

package steam

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

func newExecLauncher(cfg LauncherConfig) *execLauncher {
	cmd := cfg.SteamCmd
	if cmd == "" {
		cmd = "steam"
	}
	return &execLauncher{argv: []string{cmd}, log: cfg.Log}
}

func (e *execLauncher) available() bool {
	_, err := exec.LookPath(e.argv[0])
	return err == nil
}

// detach puts the child in its own session so it survives us and does not
// receive our terminal signals.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func shellCommand(s string) *exec.Cmd { return exec.Command("/bin/sh", "-c", s) }

// pipeLauncher writes the URI to the FIFO the Linux client reads commands
// from (~/.steam/steam.pipe). This is how a second `steam steam://...`
// invocation reaches the running client, and it works across containers when
// ~/.steam is a shared volume. The exact wire format is undocumented: we write
// the bare URI followed by a newline. EXPERIMENTAL, to verify on a real client.
type pipeLauncher struct{ path string }

func newPipeLauncher(cfg LauncherConfig) (*pipeLauncher, error) {
	p := cfg.Pipe
	if p == "" {
		p = filepath.Join(homeDir(), ".steam", "steam.pipe")
	}
	return &pipeLauncher{path: p}, nil
}

func (p *pipeLauncher) Name() string { return "pipe:" + p.path }

func (p *pipeLauncher) available() bool {
	fi, err := os.Stat(p.path)
	return err == nil && fi.Mode()&os.ModeNamedPipe != 0
}

func (p *pipeLauncher) Open(_ context.Context, uri string) error {
	if err := ValidateURI(uri); err != nil {
		return err
	}
	// O_NONBLOCK makes open fail with ENXIO instead of blocking forever when
	// no client holds the read end (Steam not running).
	f, err := os.OpenFile(p.path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, syscall.ENXIO) {
			return fmt.Errorf("%w: nobody reads %s (is Steam running?)", ErrNoLauncher, p.path)
		}
		return fmt.Errorf("open steam pipe: %w", err)
	}
	defer f.Close()
	if _, err := f.Write([]byte(uri + "\n")); err != nil {
		return fmt.Errorf("write steam pipe: %w", err)
	}
	return nil
}

// defaultClientCmd is the client command written in launch plans.
func defaultClientCmd(string) string { return "steam" }
