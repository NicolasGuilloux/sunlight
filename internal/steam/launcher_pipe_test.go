//go:build linux || darwin

package steam

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestPipeLauncher(t *testing.T) {
	pipe := filepath.Join(t.TempDir(), "steam.pipe")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Skip("mkfifo:", err)
	}
	l, err := NewLauncher(LauncherConfig{Mode: ModePipe, Pipe: pipe})
	if err != nil {
		t.Fatal(err)
	}
	// No reader: must fail fast instead of blocking.
	if err := l.Open(context.Background(), "steam://install/570"); err == nil {
		t.Fatal("expected an error without a reader")
	}
	// Reader present (stands in for the Steam client).
	r, err := os.OpenFile(pipe, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := l.Open(context.Background(), "steam://install/570"); err != nil {
		t.Fatal(err)
	}
	if err := syscall.SetNonblock(int(r.Fd()), false); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil || line != "steam://install/570\n" {
		t.Errorf("read %q, %v", line, err)
	}
}
