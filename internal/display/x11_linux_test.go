//go:build linux

package display

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestDisplayName(t *testing.T) {
	old := x11Root
	x11Root = t.TempDir()
	t.Cleanup(func() { x11Root = old })
	t.Setenv("DISPLAY", ":7")
	if d := displayName(); d != ":7" {
		t.Errorf("DISPLAY: %q", d)
	}
	t.Setenv("DISPLAY", "")
	if d := displayName(); d != "" {
		t.Errorf("no server: %q", d)
	}
	os.WriteFile(filepath.Join(x11Root, "X3"), nil, 0o644) // not a socket
	for _, n := range []string{"X5", "X1"} {
		ln, err := net.Listen("unix", filepath.Join(x11Root, n))
		if err != nil {
			t.Skip("unix sockets:", err)
		}
		defer ln.Close()
	}
	if d := displayName(); d != ":1" {
		t.Errorf("sockets: %q", d)
	}
}
