package sunshine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsLaunchCommand(t *testing.T) {
	for cmd, want := range map[string]bool{
		"/run/sunlight/sunlight launch":                   true,
		"/home/u/.local/bin/sunlight launch ":             true,
		`"C:\Program Files\Sunlight\sunlight.exe" launch`: true,
		"/run/sunlight/sunlight launch steam 1145360":     false, // one game, not the queue
		"/run/sunlight/sunlight stop":                     false,
		"setsid steam steam://open/bigpicture":            false,
		"":                                                false,
	} {
		if got := IsLaunchCommand(cmd); got != want {
			t.Errorf("%q: %v, want %v", cmd, got, want)
		}
	}
}

const sampleApps = `{
    "env": {"PATH": "$(PATH):/opt/bin"},
    "apps": [
        {"name": "Desktop", "image-path": "desktop.png"},
        {"name": "Steam Big Picture", "detached": ["setsid steam steam://open/bigpicture"], "erin-auto": true}
    ]
}`

func TestLauncherCheckAndAdd(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "apps.json")
	os.WriteFile(file, []byte(sampleApps), 0o640)
	l := &Launcher{File: file, Name: "Sunlight", Exe: "/home/u/.local/bin/sunlight"}

	c := l.Check()
	if c.Status != AppMissing || !c.Writable || c.Expected.Cmd != "/home/u/.local/bin/sunlight launch" {
		t.Fatalf("check before %+v", c)
	}
	backup, err := l.Add()
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(backup); string(b) != sampleApps {
		t.Errorf("backup %q", b)
	}
	if fi, _ := os.Stat(file); fi.Mode().Perm() != 0o640 {
		t.Errorf("mode %v", fi.Mode())
	}
	if c := l.Check(); c.Status != AppOK {
		t.Fatalf("check after %+v", c)
	}

	// Other apps and keys are kept as they were.
	var top struct {
		Env  map[string]string `json:"env"`
		Apps []map[string]any  `json:"apps"`
	}
	b, _ := os.ReadFile(file)
	if err := json.Unmarshal(b, &top); err != nil {
		t.Fatal(err)
	}
	if top.Env["PATH"] != "$(PATH):/opt/bin" || len(top.Apps) != 3 || top.Apps[1]["erin-auto"] != true {
		t.Fatalf("file %s", b)
	}
	got := top.Apps[2]
	if got["name"] != "Sunlight" || got["auto-detach"] != "false" || got["exit-timeout"] != "15" {
		t.Errorf("app %v", got)
	}
	if prep := got["prep-cmd"].([]any)[0].(map[string]any); prep["undo"] != "/home/u/.local/bin/sunlight stop" {
		t.Errorf("prep %v", prep)
	}

	// An app named Sunlight with another command is fixed in place, keeping
	// its image.
	os.WriteFile(file, []byte(`{"apps":[{"name":"Sunlight","cmd":"/old/sunlight launch steam 1","image-path":"s.png"}]}`), 0o644)
	if c := l.Check(); c.Status != AppWrongCommand || c.Command != "/old/sunlight launch steam 1" {
		t.Fatalf("wrong command %+v", c)
	}
	if _, err := l.Add(); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(file)
	if c := l.Check(); c.Status != AppOK || strings.Count(string(b), `"Sunlight"`) != 1 || !strings.Contains(string(b), "s.png") {
		t.Errorf("fixed %+v %s", c, b)
	}
}

func TestLauncherCheckCases(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "apps.json")
	l := &Launcher{File: file, Name: "Sunlight", Exe: `C:\Program Files\Sunlight\sunlight.exe`}
	if c := l.Check(); c.Status != AppMissing || !c.Writable {
		t.Errorf("no file %+v", c)
	}
	if e := l.Expected(); e.Cmd != `"C:\Program Files\Sunlight\sunlight.exe" launch` {
		t.Errorf("quoted %q", e.Cmd)
	}
	// Boost writes an empty list as "".
	os.WriteFile(file, []byte(`{"env":"","apps":""}`), 0o644)
	if c := l.Check(); c.Status != AppMissing {
		t.Errorf("empty list %+v", c)
	}
	if _, err := l.Add(); err != nil {
		t.Fatal(err)
	}
	if c := l.Check(); c.Status != AppOK {
		t.Errorf("added to empty %+v", c)
	}
	// Renamed in Sunshine.
	os.WriteFile(file, []byte(`{"apps":[{"name":"Games","cmd":"/x/sunlight launch"}]}`), 0o644)
	if c := l.Check(); c.Status != AppMissing || c.OtherName != "Games" {
		t.Errorf("renamed %+v", c)
	}
	os.WriteFile(file, []byte(`{`), 0o644)
	if c := l.Check(); c.Status != AppUnknown || c.Error == "" {
		t.Errorf("broken %+v", c)
	}
	if c := (&Launcher{Name: "Sunlight"}).Check(); c.Status != AppUnknown {
		t.Errorf("no sunshine %+v", c)
	}
}
