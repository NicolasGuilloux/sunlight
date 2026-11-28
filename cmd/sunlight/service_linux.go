package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

func unitPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "systemd", "user", "sunlight.service"), nil
}

func systemctl(args ...string) error {
	cmd := exec.Command("systemctl", append([]string{"--user"}, args...)...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("systemctl --user %v: %w", args, err)
	}
	return nil
}

func installService(exe string, serveArgs []string, print bool) error {
	unit := systemdUnit(exe, serveArgs)
	if print {
		fmt.Print(unit)
		return nil
	}
	p, err := unitPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(p, []byte(unit), 0o644); err != nil {
		return err
	}
	fmt.Println("wrote", p)
	if err := systemctl("daemon-reload"); err != nil {
		return err
	}
	if err := systemctl("enable", "--now", "sunlight.service"); err != nil {
		return err
	}
	fmt.Println(`Sunlight runs as a user service. Logs: journalctl --user -u sunlight -f
To start it at boot without logging in: loginctl enable-linger $USER`)
	return nil
}

func uninstallService() error {
	_ = systemctl("disable", "--now", "sunlight.service")
	p, err := unitPath()
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	return systemctl("daemon-reload")
}

func serviceStatus() error {
	return systemctl("status", "--no-pager", "sunlight.service")
}
