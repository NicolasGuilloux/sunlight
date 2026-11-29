package steam

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestValidateURI(t *testing.T) {
	for _, ok := range []string{"steam://install/570", "steam://uninstall/1145360", OpenBigPictureURI, CloseBigPictureURI} {
		if err := ValidateURI(ok); err != nil {
			t.Errorf("%s rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{"steam://rungameid/570", "steam://install/570;rm -rf /", "steam://install/", "http://x", "steam://install/570 --x", "steam://open/bigpicture/x", "steam://open/console", "steam://close/bigpicture;x"} {
		if err := ValidateURI(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

// fakeSteam writes a script that records its arguments, standing in for the
// steam command.
func fakeSteam(t *testing.T) (cmd, log string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake")
	}
	dir := t.TempDir()
	log = filepath.Join(dir, "calls.log")
	cmd = filepath.Join(dir, "steam")
	script := "#!/bin/sh\necho \"$@\" >> " + log + "\n"
	if err := os.WriteFile(cmd, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return cmd, log
}

func waitFor(t *testing.T, path, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil && strings.Contains(string(b), want) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	b, _ := os.ReadFile(path)
	t.Fatalf("%s does not contain %q: %q", path, want, b)
}

func TestExecLauncherAndConfirm(t *testing.T) {
	cmd, log := fakeSteam(t)
	confirmLog := filepath.Join(t.TempDir(), "confirm.log")
	l, err := NewLauncher(LauncherConfig{
		Mode:         ModeExec,
		SteamCmd:     cmd,
		ConfirmCmd:   `echo "$SUNLIGHT_ACTION $SUNLIGHT_APPID" >> ` + confirmLog,
		ConfirmDelay: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Open(context.Background(), "steam://install/570"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, log, "steam://install/570")
	waitFor(t, confirmLog, "install 570")
	if err := l.Open(context.Background(), "steam://rungameid/570"); err == nil {
		t.Error("disallowed uri opened")
	}
}

// Big Picture URIs go through the same launcher, without the confirm
// command (there is no dialog to accept).
func TestExecLauncherBigPicture(t *testing.T) {
	cmd, log := fakeSteam(t)
	confirmLog := filepath.Join(t.TempDir(), "confirm.log")
	l, err := NewLauncher(LauncherConfig{
		Mode:         ModeExec,
		SteamCmd:     cmd,
		ConfirmCmd:   `echo "$SUNLIGHT_ACTION" >> ` + confirmLog,
		ConfirmDelay: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, uri := range []string{OpenBigPictureURI, CloseBigPictureURI} {
		if err := l.Open(context.Background(), uri); err != nil {
			t.Fatal(err)
		}
		waitFor(t, log, uri)
	}
	time.Sleep(50 * time.Millisecond)
	if b, err := os.ReadFile(confirmLog); err == nil {
		t.Errorf("confirm command ran for Big Picture: %q", b)
	}
}

func TestAutoLauncherPrefersExecThenFails(t *testing.T) {
	cmd, log := fakeSteam(t)
	l, _ := NewLauncher(LauncherConfig{Mode: ModeAuto, SteamCmd: cmd, AgentSocket: "/nonexistent.sock"})
	if err := l.Open(context.Background(), "steam://install/620"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, log, "steam://install/620")
	if !strings.Contains(l.Name(), "exec:") {
		t.Errorf("name = %s", l.Name())
	}

	l, _ = NewLauncher(LauncherConfig{Mode: ModeAuto, SteamCmd: "/nonexistent/steam", Pipe: "/nonexistent/steam.pipe"})
	if err := l.Open(context.Background(), "steam://install/620"); err == nil {
		t.Error("expected ErrNoLauncher")
	}
}

func TestUnknownMode(t *testing.T) {
	if _, err := NewLauncher(LauncherConfig{Mode: "telepathy"}); err == nil {
		t.Error("unknown mode accepted")
	}
	if _, err := NewLauncher(LauncherConfig{Mode: ModeAgent}); err == nil {
		t.Error("agent mode without socket accepted")
	}
}
