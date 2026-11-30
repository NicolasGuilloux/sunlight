//go:build linux && x11integration

// Checks of the X11 window inspector against a real X server, run by hand
// (they need Xvfb, xterm and xdotool; openbox for the window manager case):
//
//	Xvfb :99 -screen 0 1280x720x24 & export DISPLAY=:99
//	xterm -geometry 80x24+20+20 & XTERM_PID=$! go test -tags x11integration -run 'TestX11Inspector$' ./internal/session/
//	openbox & xterm & XTERM_PID=$! go test -tags x11integration -run TestX11InspectorWM ./internal/session/
//
// The first runs without a window manager (root children), the second with
// one (_NET_CLIENT_LIST, _NET_WM_STATE). The Makefile does not run them.

package session

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

func xdo(t *testing.T, args ...string) string {
	out, err := exec.Command("xdotool", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("xdotool %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestX11Inspector(t *testing.T) {
	pid, _ := strconv.Atoi(os.Getenv("XTERM_PID"))
	insp, err := newPlatformInspector()
	if err != nil {
		t.Fatal(err)
	}
	defer insp.Close()
	wid := strings.Fields(xdo(t, "search", "--sync", "--pid", strconv.Itoa(pid)))[0]
	check := func(q WindowQuery, want WindowState) {
		t.Helper()
		got, err := insp.Inspect(q)
		if err != nil || got != want {
			t.Errorf("%+v: %v %v, want %v", q, got, err, want)
		}
	}
	check(WindowQuery{PIDs: []int{pid}}, WindowShown)
	check(WindowQuery{PIDs: []int{999999}}, WindowNone)
	check(WindowQuery{Title: "XTERM"}, WindowShown)
	check(WindowQuery{Title: "Steam Big Picture Mode"}, WindowNone)
	// Tree of the parent shell includes the xterm.
	check(WindowQuery{PIDs: processTree(os.Getppid())}, WindowNone)
	xdo(t, "windowmove", "--sync", wid, "0", "0")
	xdo(t, "windowsize", "--sync", wid, "1280", "720")
	time.Sleep(200 * time.Millisecond)
	t.Log(xdo(t, "getwindowgeometry", wid))
	check(WindowQuery{PIDs: []int{pid}}, WindowFullscreen)
	xdo(t, "windowunmap", "--sync", wid)
	check(WindowQuery{PIDs: []int{pid}}, WindowNone)
}

func TestX11InspectorWM(t *testing.T) {
	pid, _ := strconv.Atoi(os.Getenv("XTERM_PID"))
	insp, err := newPlatformInspector()
	if err != nil {
		t.Fatal(err)
	}
	defer insp.Close()
	x := insp.(*x11Inspector)
	wid := strings.Fields(xdo(t, "search", "--sync", "--onlyvisible", "--pid", strconv.Itoa(pid)))[0]
	if len(x.windows()) == 0 {
		t.Fatal("no client windows")
	}
	q := WindowQuery{PIDs: []int{pid}}
	st, _ := insp.Inspect(q)
	if st != WindowShown {
		t.Fatalf("framed window: %v", st)
	}
	xdo(t, "windowstate", "--add", "FULLSCREEN", wid)
	time.Sleep(300 * time.Millisecond)
	if st, _ := insp.Inspect(q); st != WindowFullscreen {
		t.Errorf("_NET_WM_STATE_FULLSCREEN: %v", st)
	}
	xdo(t, "windowstate", "--remove", "FULLSCREEN", wid)
	time.Sleep(300 * time.Millisecond)
	if st, _ := insp.Inspect(q); st != WindowShown {
		t.Errorf("back to a window: %v", st)
	}
	xdo(t, "windowminimize", "--sync", wid)
	time.Sleep(300 * time.Millisecond)
	if st, _ := insp.Inspect(q); st != WindowNone {
		t.Errorf("minimized: %v", st)
	}
}
