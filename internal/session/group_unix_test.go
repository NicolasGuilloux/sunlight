//go:build !windows

package session

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// A wrapper (AppImage runtime, shell script) starts the real game as a
// child: stopping must reach the child too.
func TestStopReachesChildProcesses(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	plan := provider.LaunchPlan{Name: "wrapped", Command: []string{"/bin/sh", "-c", "sleep 30 & echo $! > " + pidFile + "; wait"},
		Watch: provider.Watch{Kind: provider.WatchProcess}}
	r := &Runner{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Grace: 2 * time.Second}
	stop := make(chan struct{})
	done := make(chan Result, 1)
	go func() {
		res, err := r.Run(plan, nil, stop)
		if err != nil {
			t.Error(err)
		}
		done <- res
	}()
	child := waitPID(t, pidFile)
	close(stop)
	if res := <-done; res.Reason != "stopped" {
		t.Errorf("result %+v", res)
	}
	waitGone(t, child)
}

// An orphaned process game (its runner was killed) is stopped through its
// process group.
func TestStopOrphanedProcessGame(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	r := &Runner{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Grace: 2 * time.Second, Poll: 50 * time.Millisecond}
	plan := provider.LaunchPlan{Name: "orphan", Command: []string{"/bin/sh", "-c", "sleep 30 & echo $! > " + pidFile + "; wait"},
		Watch: provider.Watch{Kind: provider.WatchProcess}}
	cmd, err := r.command(plan)
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go cmd.Wait()
	child := waitPID(t, pidFile)
	plan.Watch.PID = cmd.Process.Pid
	found, err := r.Stop(plan)
	if err != nil || !found {
		t.Fatalf("stop: %v %v", found, err)
	}
	waitGone(t, child)
	if found, _ := r.Stop(plan); found {
		t.Error("found again after stop")
	}
}

func waitPID(t *testing.T, file string) int {
	t.Helper()
	for i := 0; i < 100; i++ {
		if b, err := os.ReadFile(file); err == nil && len(strings.TrimSpace(string(b))) > 0 {
			pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
			return pid
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("child never started")
	return 0
}

func waitGone(t *testing.T, pid int) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if processGone(pid) {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Errorf("child %d still running", pid)
}
