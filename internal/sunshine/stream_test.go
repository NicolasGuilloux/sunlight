package sunshine

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// idle: Sunshine's TCP listeners only (seen on steam-headless, no stream).
func idleTable() socketTable {
	return socketTable{
		udp:         map[int]bool{5353: true},
		listen:      map[int]bool{47984: true, 47989: true, 47990: true, 48010: true},
		established: map[int]bool{47984: true},
	}
}

func fakeSockets(t *testing.T, tab socketTable, err error) {
	t.Helper()
	orig := readSockets
	readSockets = func() (socketTable, error) { return tab, err }
	t.Cleanup(func() { readSockets = orig })
}

func TestStreamingFromSockets(t *testing.T) {
	dir := t.TempDir()
	w := StreamWatch{ConfigDir: dir}
	// A stale log claiming a stream does not matter when the sockets are
	// readable: they follow Sunshine's own session lifetime.
	os.WriteFile(filepath.Join(dir, "sunshine.log"), []byte("Info: CLIENT CONNECTED\n"), 0o644)

	fakeSockets(t, idleTable(), nil)
	if busy, why := streamingEN(w); busy {
		t.Errorf("idle Sunshine seen as streaming: %s", why)
	}
	for _, port := range []int{47998, 47999, 48000} {
		tab := idleTable()
		tab.udp[port] = true
		fakeSockets(t, tab, nil)
		if busy, why := streamingEN(w); !busy || !strings.Contains(why, "streaming") {
			t.Errorf("udp %d: %v %q", port, busy, why)
		}
	}
	tab := idleTable()
	tab.established[48010] = true
	fakeSockets(t, tab, nil)
	if busy, why := streamingEN(w); !busy || !strings.Contains(why, "starting") {
		t.Errorf("rtsp handshake: %v %q", busy, why)
	}

	// Another base port from sunshine.conf.
	conf := filepath.Join(dir, "sunshine.conf")
	os.WriteFile(conf, []byte("port = 50000\n"), 0o644)
	w.ConfigFile = conf
	tab = socketTable{udp: map[int]bool{47998: true}, listen: map[int]bool{49995: true, 50000: true, 50021: true}, established: map[int]bool{}}
	fakeSockets(t, tab, nil)
	if busy, _ := streamingEN(w); busy {
		t.Error("default video port counted with port = 50000")
	}
	tab.udp[50009] = true
	if busy, _ := streamingEN(w); !busy {
		t.Error("video port 50009 not seen")
	}
}

func TestStreamingFallsBackToTheLog(t *testing.T) {
	dir := t.TempDir()
	w := StreamWatch{ConfigDir: dir}
	logf := filepath.Join(dir, "sunshine.log")

	// Sunshine's listeners are not visible (another network namespace):
	// the socket table proves nothing.
	fakeSockets(t, socketTable{udp: map[int]bool{}, listen: map[int]bool{22: true}, established: map[int]bool{}}, nil)
	os.WriteFile(logf, []byte(readFixture(t, "sunshine-stream.log")), 0o644)
	if busy, why := streamingEN(w); !busy || !strings.Contains(why, "log") {
		t.Errorf("log with an open stream: %v %q", busy, why)
	}
	os.WriteFile(logf, []byte(readFixture(t, "sunshine-stream.log")+readFixture(t, "sunshine-stream-end.log")), 0o644)
	if busy, why := streamingEN(w); busy {
		t.Errorf("log after the stream ended: %q", why)
	}

	// No socket table, no log: assume a stream.
	fakeSockets(t, socketTable{}, errors.New("no table"))
	os.Remove(logf)
	if busy, why := streamingEN(w); !busy || !strings.Contains(why, "cannot tell") {
		t.Errorf("nothing readable: %v %q", busy, why)
	}
	// log_path from sunshine.conf.
	conf := filepath.Join(dir, "sunshine.conf")
	os.WriteFile(conf, []byte("log_path = logs/s.log\n"), 0o644)
	os.MkdirAll(filepath.Join(dir, "logs"), 0o755)
	os.WriteFile(filepath.Join(dir, "logs", "s.log"), []byte("Info: Configuration UI available at [https://localhost:47990]\n"), 0o644)
	w.ConfigFile = conf
	if busy, why := streamingEN(w); busy {
		t.Errorf("fresh log: %q", why)
	}
}

func TestLogStreaming(t *testing.T) {
	for _, c := range []struct {
		log  string
		want bool
	}{
		{"", false},
		{"New streaming session started [active sessions: 1]\n", true},
		{"New streaming session started [active sessions: 1]\nCLIENT CONNECTED\nNew streaming session started [active sessions: 2]\nCLIENT CONNECTED\nCLIENT DISCONNECTED\n", true},
		{"New streaming session started [active sessions: 1]\nCLIENT CONNECTED\nNew streaming session started [active sessions: 2]\nCLIENT CONNECTED\nCLIENT DISCONNECTED\nCLIENT DISCONNECTED\n", false},
		{"New streaming session started [active sessions: 1]\nSession ended\n", false},
		// Older logs: client lines only.
		{"CLIENT CONNECTED\n", true},
		{"CLIENT CONNECTED\nCLIENT DISCONNECTED\n", false},
		{"CLIENT CONNECTED\n[2026-11-29 20:00:00]: Info: 192.168.2.10: Ping Timeout\n", false},
	} {
		if got := logStreaming([]byte(c.log)); got != c.want {
			t.Errorf("%q: %v, want %v", c.log, got, c.want)
		}
	}
}

func readFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// streamingEN is Streaming with the reason in English.
func streamingEN(w StreamWatch) (bool, string) {
	busy, why := w.Streaming()
	return busy, why.String("en")
}
