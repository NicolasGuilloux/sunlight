//go:build !windows

package sunshine

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

func shellCommand(ctx context.Context, s string) *exec.Cmd {
	return exec.CommandContext(ctx, "/bin/sh", "-c", s)
}

// DefaultRestarter restarts the systemd unit running Sunshine:
// steam-headless-sunshine (the steam-headless image; a system unit, which
// its user may restart), else the user unit sunshine (Sunshine's packages).
// Both leave Sunlight and the Steam client alone (other units).
func DefaultRestarter() (Restarter, string) {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return nil, "no systemctl: set --sunshine-restart-cmd"
	}
	if unitLoaded(false, "steam-headless-sunshine") {
		return CommandRestarter{Cmd: "systemctl restart steam-headless-sunshine"}, ""
	}
	if unitLoaded(true, "sunshine") {
		return CommandRestarter{Cmd: "systemctl --user restart sunshine"}, ""
	}
	return nil, "no steam-headless-sunshine or user sunshine unit: set --sunshine-restart-cmd"
}

func unitLoaded(user bool, unit string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	args := []string{"show", "-p", "LoadState", "--value", unit}
	if user {
		args = append([]string{"--user"}, args...)
	}
	out, err := exec.CommandContext(ctx, "systemctl", args...).Output()
	return err == nil && strings.TrimSpace(string(out)) == "loaded"
}
