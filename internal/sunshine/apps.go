package sunshine

// apps.json (Sunshine's src/process.cpp, Boost property tree JSON: values
// are strings): {"env": {...}, "apps": [{"name", "cmd", "prep-cmd": [{"do",
// "undo"}], "detached": [...], "auto-detach", "wait-all", "exit-timeout",
// "image-path", ...}]}. Sunshine reads it when it starts, and again each
// time an app is saved from its web UI (which re-reads the file first, so
// an entry added here is kept).

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// App is the part of a Sunshine app Sunlight cares about.
type App struct {
	Name        string    `json:"name"`
	Cmd         string    `json:"cmd,omitempty"`
	PrepCmd     []PrepCmd `json:"prep-cmd,omitempty"`
	AutoDetach  string    `json:"auto-detach,omitempty"`
	WaitAll     string    `json:"wait-all,omitempty"`
	ExitTimeout string    `json:"exit-timeout,omitempty"`
}

// PrepCmd runs before (do) and after (undo) a stream of the app.
type PrepCmd struct {
	Do   string `json:"do"`
	Undo string `json:"undo"`
}

// App states reported by Launcher.Check.
const (
	AppOK           = "ok"            // an app named Name runs `sunlight launch`
	AppMissing      = "missing"       // no app named Name: games cannot start
	AppWrongCommand = "wrong_command" // an app named Name runs something else
	AppUnknown      = "unknown"       // apps.json cannot be read (or Sunshine was not found)
)

// AppCheck is what Launcher.Check found.
type AppCheck struct {
	Status string `json:"status"`
	// Name is the app Moonshine streams to start a game (--sunshine-app).
	Name string `json:"name"`
	// File is Sunshine's apps.json.
	File string `json:"file,omitempty"`
	// Command is the current command of the app named Name.
	Command string `json:"command,omitempty"`
	// OtherName is an app with another name that runs `sunlight launch`
	// (the Sunlight app renamed in Sunshine).
	OtherName string `json:"other_name,omitempty"`
	Error     string `json:"error,omitempty"`
	// Expected is the app Add writes.
	Expected App `json:"expected"`
	// Writable reports whether Add can write apps.json.
	Writable bool `json:"writable"`
}

// Launcher checks that Sunshine has the generic app whose command is
// `sunlight launch`, and adds it on request.
type Launcher struct {
	// File is Sunshine's apps.json ("" when Sunshine was not found).
	File string
	// Name is the app name (--sunshine-app).
	Name string
	// Exe is the sunlight executable as Sunshine runs it.
	Exe string
}

var launchRE = regexp.MustCompile(`(?i)sunlight(\.exe)?"?\s+launch\s*$`)

// IsLaunchCommand reports whether cmd is `<path>/sunlight launch`, without
// a game: the command that starts the game Moonshine queued.
func IsLaunchCommand(cmd string) bool { return launchRE.MatchString(strings.TrimSpace(cmd)) }

// Expected returns the app Add writes.
func (l *Launcher) Expected() App {
	exe := l.Exe
	if exe == "" {
		exe = "sunlight"
	}
	if strings.ContainsAny(exe, " \t") {
		exe = `"` + exe + `"`
	}
	return App{
		Name:        l.Name,
		Cmd:         exe + " launch",
		PrepCmd:     []PrepCmd{{Do: "", Undo: exe + " stop"}},
		AutoDetach:  "false",
		WaitAll:     "true",
		ExitTimeout: "15",
	}
}

// Check reads apps.json and reports whether the app is there.
func (l *Launcher) Check() AppCheck {
	c := AppCheck{Status: AppUnknown, Name: l.Name, File: l.File, Expected: l.Expected()}
	if l.File == "" {
		c.Error = "Sunshine's config directory was not found (see --sunshine-config)"
		return c
	}
	apps, err := readApps(l.File)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		apps = nil // Sunshine has no app at all
	case err != nil:
		c.Error = err.Error()
		return c
	}
	c.Writable = writable(l.File)
	c.Status = AppMissing
	for _, a := range apps {
		if a.Name == l.Name {
			c.Command = a.Cmd
			if IsLaunchCommand(a.Cmd) {
				c.Status = AppOK
			} else {
				c.Status = AppWrongCommand
			}
			return c
		}
		if c.OtherName == "" && IsLaunchCommand(a.Cmd) {
			c.OtherName = a.Name
		}
	}
	return c
}

// Add writes the app to apps.json, keeping every other app as it is. An
// app already named Name gets the expected command (its other settings,
// such as its image, stay). The previous file is kept next to it as
// apps.json.bak-sunlight-<time>, whose path is returned ("" when there was
// no file). Sunshine loads the change when it restarts, or when an app is
// saved from its web UI.
func (l *Launcher) Add() (string, error) {
	if l.File == "" {
		return "", errors.New("Sunshine's config directory was not found (see --sunshine-config)")
	}
	mode := fs.FileMode(0o644)
	old, err := os.ReadFile(l.File)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		old = nil
	case err != nil:
		return "", err
	default:
		if fi, err := os.Stat(l.File); err == nil {
			mode = fi.Mode().Perm()
		}
	}
	out, err := withApp(old, l.Expected())
	if err != nil {
		return "", err
	}
	var backup string
	if old != nil {
		backup = l.File + ".bak-sunlight-" + time.Now().Format("20060102-150405")
		if err := os.WriteFile(backup, old, mode); err != nil {
			return "", fmt.Errorf("backup: %w", err)
		}
	}
	// Atomic when the directory can be written; else in place (a file
	// writable in a read-only directory).
	tmp := l.File + ".sunlight.tmp"
	if err := os.WriteFile(tmp, out, mode); err == nil {
		if err := os.Rename(tmp, l.File); err == nil {
			return backup, nil
		}
		os.Remove(tmp)
	}
	return backup, os.WriteFile(l.File, out, mode)
}

// withApp returns apps.json (data, nil for none) with app added, or set on
// the app of the same name. Other apps are copied byte for byte.
func withApp(data []byte, app App) ([]byte, error) {
	top := map[string]json.RawMessage{}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &top); err != nil {
			return nil, fmt.Errorf("apps.json: %w", err)
		}
	}
	var apps []json.RawMessage
	if raw, ok := top["apps"]; ok && !isEmptyValue(raw) {
		if err := json.Unmarshal(raw, &apps); err != nil {
			return nil, fmt.Errorf("apps.json: apps: %w", err)
		}
	}
	fields := map[string]any{
		"name":         app.Name,
		"cmd":          app.Cmd,
		"prep-cmd":     app.PrepCmd,
		"auto-detach":  app.AutoDetach,
		"wait-all":     app.WaitAll,
		"exit-timeout": app.ExitTimeout,
	}
	replaced := false
	for i, raw := range apps {
		var cur map[string]any
		if json.Unmarshal(raw, &cur) != nil || cur["name"] != app.Name {
			continue
		}
		for k, v := range fields {
			cur[k] = v
		}
		b, err := json.Marshal(cur)
		if err != nil {
			return nil, err
		}
		apps[i], replaced = b, true
		break
	}
	if !replaced {
		b, err := json.Marshal(app) // struct order: name first, like Sunshine's entries
		if err != nil {
			return nil, err
		}
		apps = append(apps, b)
	}
	b, err := json.Marshal(apps)
	if err != nil {
		return nil, err
	}
	top["apps"] = b
	if _, ok := top["env"]; !ok {
		top["env"] = json.RawMessage("{}")
	}
	out, err := json.MarshalIndent(top, "", "    ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// readApps returns the apps of apps.json.
func readApps(path string) ([]App, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var top struct {
		Apps json.RawMessage `json:"apps"`
	}
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	if isEmptyValue(top.Apps) {
		return nil, nil
	}
	var raw []json.RawMessage
	if err := json.Unmarshal(top.Apps, &raw); err != nil {
		return nil, fmt.Errorf("%s: apps: %w", filepath.Base(path), err)
	}
	apps := make([]App, 0, len(raw))
	for _, r := range raw {
		var a struct {
			Name string `json:"name"`
			Cmd  any    `json:"cmd"`
		}
		if json.Unmarshal(r, &a) != nil {
			continue
		}
		cmd, _ := a.Cmd.(string)
		apps = append(apps, App{Name: a.Name, Cmd: cmd})
	}
	return apps, nil
}

// isEmptyValue reports a missing list: absent, null, or "" (how Boost
// writes an empty list).
func isEmptyValue(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return s == "" || s == "null" || s == `""`
}

// writable reports whether path (or, when it does not exist, its directory)
// can be written, without changing it.
func writable(path string) bool {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err == nil {
		f.Close()
		return true
	}
	return errors.Is(err, fs.ErrNotExist) && dirWritable(filepath.Dir(path))
}

func dirWritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".sunlight-check-*")
	if err != nil {
		return false
	}
	name := f.Name()
	f.Close()
	os.Remove(name)
	return true
}
