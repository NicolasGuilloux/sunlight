//go:build !windows

package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

func TestReadyCommandProbe(t *testing.T) {
	dir := t.TempDir()
	flag := filepath.Join(dir, "ready")
	env := filepath.Join(dir, "env")
	cmd := `echo "$SUNLIGHT_GAME_ID $SUNLIGHT_PIDS" > ` + env + `; test -f ` + flag
	p := plan(provider.ReadyConfig{Probes: []provider.ReadyProbe{{Type: "command", Command: cmd, Shell: true, IntervalMS: 20}}})
	w := startWatch(readyRunner(nil), p, []int{200, 201}, 5*time.Second)
	close(w.started)
	w.none(t, 100*time.Millisecond)
	os.WriteFile(flag, nil, 0o644)
	r := w.report(t, 2*time.Second)
	if r.reason != ReadyCommand || !r.det.Probes[0].Matched || r.det.Probes[0].Checks < 2 {
		t.Fatalf("report %+v", r)
	}
	w.finish(t)
	if b, _ := os.ReadFile(env); strings.TrimSpace(string(b)) != "570 200 201" {
		t.Errorf("command environment %q", b)
	}
}

func TestReadyCommandProbeFailureRecorded(t *testing.T) {
	p := plan(provider.ReadyConfig{Probes: []provider.ReadyProbe{{Type: "command", Command: "sh -c 'echo not yet; exit 3'", IntervalMS: 10}}})
	w := startWatch(readyRunner(nil), p, nil, 150*time.Millisecond)
	close(w.started)
	r := w.report(t, 2*time.Second)
	if r.reason != ReadyTimeout || !strings.Contains(r.det.Probes[0].Error, "exit status 3: not yet") {
		t.Fatalf("report %+v", r)
	}
	w.finish(t)
}

func TestReadyCommandSlowRunNotStartedTwice(t *testing.T) {
	dir := t.TempDir()
	count := filepath.Join(dir, "count")
	p := plan(provider.ReadyConfig{Probes: []provider.ReadyProbe{{Type: "command", Shell: true, IntervalMS: 5,
		Command: "echo x >> " + count + "; sleep 0.3; exit 1"}}})
	w := startWatch(readyRunner(nil), p, nil, 250*time.Millisecond)
	close(w.started)
	w.report(t, 2*time.Second)
	w.finish(t)
	if b, _ := os.ReadFile(count); strings.Count(string(b), "x") != 1 {
		t.Errorf("runs: %q", b)
	}
}
