package main

import (
	"fmt"
	"os"
	"os/exec"
)

const taskName = "Sunlight"

func schtasks(args ...string) error {
	cmd := exec.Command("schtasks", args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("schtasks %v: %w", args, err)
	}
	return nil
}

// installService creates a scheduled task run at logon as the current user,
// the only way to reach HKCU and the user's Steam client (a Windows service
// runs in session 0 as another account).
func installService(exe string, serveArgs []string, print bool) error {
	tr, err := windowsTaskCommand(exe, serveArgs)
	if err != nil {
		return err
	}
	args := []string{"/Create", "/TN", taskName, "/SC", "ONLOGON", "/RL", "LIMITED", "/F", "/TR", tr}
	if print {
		fmt.Println("schtasks", args)
		return nil
	}
	if err := schtasks(args...); err != nil {
		return err
	}
	if err := schtasks("/Run", "/TN", taskName); err != nil {
		return err
	}
	fmt.Println(`Sunlight starts at logon. Logs: %AppData%\sunlight\sunlight.log`)
	return nil
}

func uninstallService() error {
	_ = schtasks("/End", "/TN", taskName)
	return schtasks("/Delete", "/TN", taskName, "/F")
}

func serviceStatus() error { return schtasks("/Query", "/TN", taskName, "/V", "/FO", "LIST") }
