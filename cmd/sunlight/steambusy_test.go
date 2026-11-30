package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/session"
	"github.com/NicolasGuilloux/sunlight/internal/sunshine"
)

func TestSteamBusy(t *testing.T) {
	m := &session.Manager{}
	if why := steamBusy(m, nil)().String("en"); why != "" {
		t.Errorf("idle without Sunshine: %q", why)
	}
	// A Sunshine whose ports are not visible here (none runs in the test):
	// its log decides.
	dir := t.TempDir()
	logf := filepath.Join(dir, "sunshine.log")
	os.WriteFile(logf, []byte("[2026-11-29 20:17:58.558]: Info: New streaming session started [active sessions: 1]\n"), 0o644)
	w := &sunshine.StreamWatch{ConfigDir: dir}
	if why := steamBusy(m, w)().String("en"); !strings.Contains(why, "streaming") {
		t.Errorf("stream in the log: %q", why)
	}
	os.WriteFile(logf, []byte("[2026-11-29 20:18:05.897]: Info: CLIENT DISCONNECTED\n"), 0o644)
	if why := steamBusy(m, w)().String("en"); why != "" {
		t.Errorf("after the stream: %q", why)
	}
}
