//go:build linux && x11integration

// Checks against a real X server, run by hand (they need Xvfb, xterm and
// xdotool; openbox for the window manager case):
//
//	Xvfb :99 -screen 0 1280x720x24 & export DISPLAY=:99
//	xterm -geometry 80x24+20+20 & XTERM_PID=$! go test -tags x11integration -run 'TestX11$' ./internal/display/
//	openbox & xterm & XTERM_PID=$! go test -tags x11integration -run TestX11WM ./internal/display/
//
// The first runs without a window manager (root children), the second with
// one (_NET_CLIENT_LIST, _NET_WM_STATE). TestX11Probe only lists what it
// sees (windows, owners, states, a capture score), for a real PC. The
// Makefile does not run them.

package display

import (
	"image/png"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/imgmatch"
	"github.com/jezek/xgb/xproto"
)

func xdo(t *testing.T, args ...string) string {
	out, err := exec.Command("xdotool", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("xdotool %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestX11(t *testing.T) {
	pid, _ := strconv.Atoi(os.Getenv("XTERM_PID"))
	d, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	wid := strings.Fields(xdo(t, "search", "--sync", "--pid", strconv.Itoa(pid)))[0]
	check := func(q Query, want State) {
		t.Helper()
		got, err := d.Windows(q)
		if err != nil || got != want {
			t.Errorf("%+v: %v %v, want %v", q, got, err, want)
		}
	}
	check(Query{PIDs: []int{pid}}, Shown)
	check(Query{PIDs: []int{999999}}, None)
	check(Query{PIDs: []int{pid}, Title: regexp.MustCompile("^nothing$")}, None)
	check(Query{Title: regexp.MustCompile("(?i)XTERM"), AnyOwner: true}, Shown)
	check(Query{Title: regexp.MustCompile("Steam Big Picture Mode"), AnyOwner: true}, None)
	xdo(t, "windowmove", "--sync", wid, "0", "0")
	xdo(t, "windowsize", "--sync", wid, "1280", "720")
	time.Sleep(200 * time.Millisecond)
	check(Query{PIDs: []int{pid}}, Fullscreen)

	// Capture: the same region twice matches itself, and a reference of
	// the terminal does not match an empty corner.
	img, err := d.Capture(imgmatch.Region{X: 0, Y: 0, W: 0.5, H: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 640 || b.Dy() != 360 {
		t.Errorf("capture %v", b)
	}
	ref := imgmatch.Template(img)
	again, _ := d.Capture(imgmatch.Region{X: 0, Y: 0, W: 0.5, H: 0.5})
	if s := imgmatch.Match(ref, again); s < 0.99 {
		t.Errorf("same region: %.3f", s)
	}
	// As on a rootless Xwayland (KWin): the root cannot be read and an
	// InputOnly window covers the screen. The terminal is read instead.
	x := d.(*x11Display)
	io, _ := xproto.NewWindowId(x.c)
	xproto.CreateWindow(x.c, 0, io, x.root, 0, 0, 1280, 720, 0, xproto.WindowClassInputOnly, 0, xproto.CwOverrideRedirect, []uint32{1})
	xproto.MapWindow(x.c, io)
	x.noRoot = true
	time.Sleep(200 * time.Millisecond)
	if st, _ := d.Windows(Query{Title: regexp.MustCompile(".*"), AnyOwner: true}); st != Fullscreen {
		t.Errorf("terminal %v", st) // the InputOnly window does not count, the terminal does
	}
	viaWindow, err := d.Capture(imgmatch.Region{X: 0, Y: 0, W: 0.5, H: 0.5})
	if err != nil {
		t.Fatalf("capture without the root: %v", err)
	}
	if b := viaWindow.Bounds(); b.Dx() != 640 || b.Dy() != 360 {
		t.Errorf("capture through the window %v", b)
	}
	again2, _ := d.Capture(imgmatch.Region{X: 0, Y: 0, W: 0.5, H: 0.5})
	if s := imgmatch.Match(imgmatch.Template(viaWindow), again2); s < 0.99 {
		t.Errorf("capture through the window, twice: %.3f", s)
	}
	xproto.DestroyWindow(x.c, io)
	x.noRoot = false

	xdo(t, "windowunmap", "--sync", wid)
	check(Query{PIDs: []int{pid}}, None)
	gone, _ := d.Capture(imgmatch.Region{X: 0, Y: 0, W: 0.5, H: 0.5})
	if s := imgmatch.Match(ref, gone); s > 0.5 {
		t.Errorf("terminal gone, still matches: %.3f", s)
	}
}

func TestX11WM(t *testing.T) {
	pid, _ := strconv.Atoi(os.Getenv("XTERM_PID"))
	d, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	x := d.(*x11Display)
	wid := strings.Fields(xdo(t, "search", "--sync", "--onlyvisible", "--pid", strconv.Itoa(pid)))[0]
	if len(x.windows(false)) == 0 {
		t.Fatal("no client windows")
	}
	q := Query{PIDs: []int{pid}}
	if st, _ := d.Windows(q); st != Shown {
		t.Fatalf("framed window: %v", st)
	}
	xdo(t, "windowstate", "--add", "FULLSCREEN", wid)
	time.Sleep(300 * time.Millisecond)
	if st, _ := d.Windows(q); st != Fullscreen {
		t.Errorf("_NET_WM_STATE_FULLSCREEN: %v", st)
	}
	xdo(t, "windowstate", "--remove", "FULLSCREEN", wid)
	time.Sleep(300 * time.Millisecond)
	if st, _ := d.Windows(q); st != Shown {
		t.Errorf("back to a window: %v", st)
	}
	xdo(t, "windowminimize", "--sync", wid)
	time.Sleep(300 * time.Millisecond)
	if st, _ := d.Windows(q); st != None {
		t.Errorf("minimized: %v", st)
	}
}

func TestX11Probe(t *testing.T) {
	d, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	x := d.(*x11Display)
	screen, err := x.screen()
	t.Logf("display %s, root %dx%d %v", x.name, screen.w, screen.h, err)
	for _, w := range x.windows(true) {
		st, r := x.state(w, screen)
		t.Logf("window %d pid %d title %q state %v rect %+v", w, x.pid(w), x.title(w), st, r)
	}
	if _, err := xproto.GetImage(x.c, xproto.ImageFormatZPixmap, xproto.Drawable(x.root), 0, 0, 1, 1, 0xffffffff).Reply(); err != nil {
		t.Logf("root GetImage: %v", err)
	}
	for _, c := range x.captureCandidates(screen) {
		t.Logf("capture candidate %d pid %d title %q rect %+v", c.w, x.pid(c.w), x.title(c.w), c.r)
	}
	start := time.Now()
	img, err := d.Capture(imgmatch.Region{})
	if err != nil {
		t.Logf("capture: %v", err)
		return
	}
	t.Logf("capture %v in %s", img.Bounds(), time.Since(start))
	if path := os.Getenv("X11_PROBE_SAVE"); path != "" { // a reference to crop
		f, err := os.Create(path)
		if err == nil {
			err = png.Encode(f, img)
			f.Close()
		}
		t.Logf("saved %s: %v", path, err)
	}
	ref := imgmatch.Template(img)
	img2, _ := d.Capture(imgmatch.Region{})
	t.Logf("score against itself 1 s later: %.3f", imgmatch.Match(ref, img2))
}
