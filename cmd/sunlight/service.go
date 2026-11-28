package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const serviceUsage = `Usage:
  sunlight service install [--print] [serve flags...]   start Sunlight at logon, now and after reboots
  sunlight service uninstall                            remove it
  sunlight service status                               show its state

Linux: a systemd user unit (~/.config/systemd/user/sunlight.service) that
also reads ~/.config/sunlight/sunlight.env (SUNLIGHT_* variables). Run
"loginctl enable-linger $USER" to start it at boot without a login.
Windows: a scheduled task "Sunlight" run at logon as the current user (the
Steam user), with the console hidden and logs in <data-dir>\sunlight.log.
Docker: not needed, use the container restart policy.
`

// runServiceCmd installs Sunlight as a background service of the current
// user: the server must run as the Steam user to read its library, registry
// and client.
func runServiceCmd(args []string) error {
	if len(args) == 0 {
		fmt.Print(serviceUsage)
		return errors.New("missing service command")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	switch args[0] {
	case "install":
		print := false
		var serveArgs []string
		for _, a := range args[1:] {
			if a == "--print" || a == "-print" {
				print = true
				continue
			}
			serveArgs = append(serveArgs, a)
		}
		// Validate the flags now rather than in a crash loop.
		if _, err := parseServe(append([]string{}, serveArgs...)); err != nil {
			return fmt.Errorf("invalid serve flags: %w", err)
		}
		return installService(exe, serveArgs, print)
	case "uninstall":
		return uninstallService()
	case "status":
		return serviceStatus()
	case "help", "-h", "--help":
		fmt.Print(serviceUsage)
		return nil
	}
	fmt.Print(serviceUsage)
	return fmt.Errorf("unknown service command %q", args[0])
}

// systemdUnit renders the user unit.
func systemdUnit(exe string, serveArgs []string) string {
	argv := append([]string{exe, "serve"}, serveArgs...)
	for i, a := range argv {
		argv[i] = systemdQuote(a)
	}
	return `[Unit]
Description=Sunlight, Moonshine companion
After=network-online.target

[Service]
Type=simple
EnvironmentFile=-%h/.config/sunlight/sunlight.env
ExecStart=` + strings.Join(argv, " ") + `
Restart=on-failure
RestartSec=5

[Install]
WantedBy=default.target
`
}

// systemdQuote quotes an ExecStart argument: specifiers (%) are doubled,
// arguments with spaces, quotes or backslashes are double-quoted.
func systemdQuote(s string) string {
	s = strings.ReplaceAll(s, "%", "%%")
	if s != "" && !strings.ContainsAny(s, " \t\"'\\;$") {
		return s
	}
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `$$`)
	return `"` + r.Replace(s) + `"`
}

// windowsTaskCommand is the action of the scheduled task. schtasks limits it
// to 261 characters; longer configurations belong in SUNLIGHT_* user
// environment variables (setx).
func windowsTaskCommand(exe string, serveArgs []string) (string, error) {
	parts := []string{`"` + exe + `"`, "serve", "--hide-console"}
	for _, a := range serveArgs {
		if strings.ContainsAny(a, ` "`) {
			a = `"` + strings.ReplaceAll(a, `"`, `\"`) + `"`
		}
		parts = append(parts, a)
	}
	cmd := strings.Join(parts, " ")
	if len(cmd) > 261 {
		return "", fmt.Errorf("the task command is %d characters, schtasks allows 261: set the options as SUNLIGHT_* user variables (setx SUNLIGHT_STEAMGRIDDB_API_KEY ...) instead of flags", len(cmd))
	}
	return cmd, nil
}
