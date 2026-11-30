package display

import (
	"errors"
	"fmt"
	"image"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"

	"github.com/NicolasGuilloux/sunlight/internal/imgmatch"
)

func init() {
	// xgb logs connection problems to stderr; callers report them.
	xgb.Logger = log.New(io.Discard, "", 0)
}

// x11Root is where X servers create their sockets; tests replace it.
var x11Root = "/tmp/.X11-unix"

// displayName is DISPLAY, or else the X server found in /tmp/.X11-unix
// (the lowest number): the runner inherits DISPLAY from Sunshine, the
// server (a systemd user unit) usually has none.
func displayName() string {
	if d := os.Getenv("DISPLAY"); d != "" {
		return d
	}
	entries, err := os.ReadDir(x11Root)
	if err != nil {
		return ""
	}
	var nums []int
	for _, e := range entries {
		if n, err := strconv.Atoi(strings.TrimPrefix(e.Name(), "X")); err == nil && strings.HasPrefix(e.Name(), "X") {
			if fi, err := os.Stat(filepath.Join(x11Root, e.Name())); err == nil && fi.Mode()&os.ModeSocket != 0 {
				nums = append(nums, n)
			}
		}
	}
	if len(nums) == 0 {
		return ""
	}
	sort.Ints(nums)
	return ":" + strconv.Itoa(nums[0])
}

// x11Display speaks the X11 protocol directly (no xprop, xdotool or
// libX11). steam-headless runs Xorg, or KWin with a rootless Xwayland where
// Proton and SDL2 games still draw through X11.
//
// A window belongs to the game when its _NET_WM_PID is one of the game's
// processes (SDL, GTK, Qt, Wine and Proton set it). It is full screen when
// it is viewable, covers the root window, is the topmost visible window and
// has the focus (Evaluate); _NET_WM_STATE_FULLSCREEN alone does not count.
// Hidden (minimized) and unmapped windows are skipped.
type x11Display struct {
	c    *xgb.Conn
	name string
	root xproto.Window
	lsb  bool // image byte order of the server
	bpp  map[byte]byte
	// noRoot skips the root window in Capture, as a rootless Xwayland
	// refuses it (tests on Xvfb).
	noRoot bool
	atom   struct {
		clientList, stacking, active, pid, state, fullscreen, hidden, name, utf8 xproto.Atom
	}
	// kwin follows KWin's own stack (KDE Wayland), started at the first
	// Windows call; nil without KWin.
	kwin      *kwinWatch
	kwinTried bool
	kwinErr   error
}

func open() (Display, error) {
	name := displayName()
	if name == "" {
		return nil, fmt.Errorf("%w: DISPLAY is not set and no X server socket was found", ErrNoDisplay)
	}
	c, err := xgb.NewConnDisplay(name)
	if err != nil {
		return nil, fmt.Errorf("%w: X display %s: %v", ErrNoDisplay, name, err)
	}
	setup := xproto.Setup(c)
	x := &x11Display{c: c, name: name, root: setup.DefaultScreen(c).Root,
		lsb: setup.ImageByteOrder == xproto.ImageOrderLSBFirst, bpp: map[byte]byte{}}
	for _, f := range setup.PixmapFormats {
		x.bpp[f.Depth] = f.BitsPerPixel
	}
	for _, a := range []struct {
		p    *xproto.Atom
		name string
	}{
		{&x.atom.clientList, "_NET_CLIENT_LIST"},
		{&x.atom.stacking, "_NET_CLIENT_LIST_STACKING"},
		{&x.atom.active, "_NET_ACTIVE_WINDOW"},
		{&x.atom.pid, "_NET_WM_PID"},
		{&x.atom.state, "_NET_WM_STATE"},
		{&x.atom.fullscreen, "_NET_WM_STATE_FULLSCREEN"},
		{&x.atom.hidden, "_NET_WM_STATE_HIDDEN"},
		{&x.atom.name, "_NET_WM_NAME"},
		{&x.atom.utf8, "UTF8_STRING"},
	} {
		r, err := xproto.InternAtom(c, false, uint16(len(a.name)), a.name).Reply()
		if err != nil {
			c.Close()
			return nil, fmt.Errorf("X atom %s: %w", a.name, err)
		}
		*a.p = r.Atom
	}
	return x, nil
}

func (x *x11Display) Close() error {
	if x.kwin != nil {
		x.kwin.close()
	}
	x.c.Close()
	return nil
}

// kwinWatch returns KWin's stack follower, started on first use, or nil
// when KWin is not there (or was restarted and cannot be followed again).
func (x *x11Display) kwinWatch() *kwinWatch {
	if x.kwin != nil && !x.kwin.healthy() {
		x.kwin.close()
		x.kwin, x.kwinTried = nil, false // KWin restarted: load the script again
	}
	if !x.kwinTried {
		x.kwinTried = true
		x.kwin, x.kwinErr = openKWin(2 * time.Second)
	}
	return x.kwin
}

// Compositor says what the window states come from: "kwin" (KWin's stack
// and X11's), or "x11" with why KWin is not followed.
func (x *x11Display) Compositor() string {
	if x.kwin != nil {
		return "kwin"
	}
	if x.kwinErr != nil {
		return "x11 (" + x.kwinErr.Error() + ")"
	}
	return "x11"
}

// Follow starts following KWin's stack now, before the game shows a
// window: windows that exist when the watch starts count as painted.
func (x *x11Display) Follow() { x.kwinWatch() }

// KWin returns KWin's current window stack and the snapshots received
// since the last call (debug).
func (x *x11Display) KWin() ([]KWinSnapshot, error) {
	k := x.kwinWatch()
	if k == nil {
		return nil, x.kwinErr
	}
	return k.take(), nil
}

func (x *x11Display) screen() (rect, error) {
	rg, err := xproto.GetGeometry(x.c, xproto.Drawable(x.root)).Reply()
	if err != nil {
		return rect{}, fmt.Errorf("root window of %s: %w", x.name, err)
	}
	// The display size changes with each stream (Sunshine / steam-headless
	// follow the client's resolution): read it every time.
	return rect{0, 0, int(rg.Width), int(rg.Height)}, nil
}

// Windows returns the best state among the game's windows (Evaluate).
func (x *x11Display) Windows(q Query) (State, error) {
	m := newMatcher(q)
	if m.empty() {
		return None, nil
	}
	snap, err := x.Snapshot()
	if err != nil {
		return None, err
	}
	var kwin []KWinSnapshot
	if k := x.kwinWatch(); k != nil {
		kwin = k.take()
	}
	st := combine(snap, kwin, m)
	return st, nil
}

// Snapshot reads the client windows in stacking order, with their state,
// and the focused window.
func (x *x11Display) Snapshot() (Snapshot, error) {
	screen, err := x.screen()
	if err != nil {
		return Snapshot{}, err
	}
	s := Snapshot{ScreenW: screen.w, ScreenH: screen.h}
	if r, err := xproto.GetProperty(x.c, false, x.root, x.atom.active, xproto.AtomWindow, 0, 1).Reply(); err == nil && r.Format == 32 && len(r.Value) >= 4 {
		s.ActiveKnown, s.Active = true, xgb.Get32(r.Value)
	}
	for _, id := range x.windows(true) {
		s.Windows = append(s.Windows, x.info(id))
	}
	return s, nil
}

// info reads what Evaluate needs of one window.
func (x *x11Display) info(w xproto.Window) Window {
	out := Window{ID: uint32(w), PID: x.pid(w), Title: x.title(w)}
	attrs, err := xproto.GetWindowAttributes(x.c, w).Reply()
	if err != nil {
		return out
	}
	out.Viewable = attrs.MapState == xproto.MapStateViewable
	out.InputOnly = attrs.Class == xproto.WindowClassInputOnly
	if r, err := xproto.GetProperty(x.c, false, w, x.atom.state, xproto.AtomAtom, 0, 64).Reply(); err == nil && r.Format == 32 {
		for i := 0; i+4 <= len(r.Value); i += 4 {
			switch xproto.Atom(xgb.Get32(r.Value[i:])) {
			case x.atom.hidden:
				out.Hidden = true
			case x.atom.fullscreen:
				out.FullscreenHint = true
			}
		}
	}
	g, err := xproto.GetGeometry(x.c, xproto.Drawable(w)).Reply()
	if err != nil {
		return out
	}
	pos, err := xproto.TranslateCoordinates(x.c, w, x.root, 0, 0).Reply()
	if err != nil {
		return out
	}
	// Geometry excludes the X border; count it, as it is drawn on screen.
	bw := int(g.BorderWidth)
	out.X, out.Y, out.W, out.H = int(pos.DstX)-bw, int(pos.DstY)-bw, int(g.Width)+2*bw, int(g.Height)+2*bw
	return out
}

// windows lists the top-level client windows: the window manager's
// _NET_CLIENT_LIST (_NET_CLIENT_LIST_STACKING, bottom to top, when
// stacking matters), or without one the children of the root and their
// children (frames of a window manager without EWMH), bottom to top.
func (x *x11Display) windows(stacking bool) []xproto.Window {
	lists := []xproto.Atom{x.atom.clientList}
	if stacking {
		lists = []xproto.Atom{x.atom.stacking, x.atom.clientList}
	}
	for _, a := range lists {
		r, err := xproto.GetProperty(x.c, false, x.root, a, xproto.AtomWindow, 0, 4096).Reply()
		if err == nil && r.Format == 32 && r.ValueLen > 0 {
			out := make([]xproto.Window, 0, r.ValueLen)
			for i := 0; i+4 <= len(r.Value) && len(out) < int(r.ValueLen); i += 4 {
				out = append(out, xproto.Window(xgb.Get32(r.Value[i:])))
			}
			return out
		}
	}
	tree, err := xproto.QueryTree(x.c, x.root).Reply()
	if err != nil {
		return nil
	}
	var out []xproto.Window
	for _, w := range tree.Children {
		out = append(out, w)
		if sub, err := xproto.QueryTree(x.c, w).Reply(); err == nil {
			out = append(out, sub.Children...)
		}
	}
	return out
}

func (x *x11Display) pid(w xproto.Window) int {
	if r, err := xproto.GetProperty(x.c, false, w, x.atom.pid, xproto.AtomCardinal, 0, 1).Reply(); err == nil && r.Format == 32 && len(r.Value) >= 4 {
		return int(xgb.Get32(r.Value))
	}
	return 0
}

func (x *x11Display) title(w xproto.Window) string {
	if r, err := xproto.GetProperty(x.c, false, w, x.atom.name, x.atom.utf8, 0, 256).Reply(); err == nil && len(r.Value) > 0 {
		return string(r.Value)
	}
	if r, err := xproto.GetProperty(x.c, false, w, xproto.AtomWmName, xproto.GetPropertyTypeAny, 0, 256).Reply(); err == nil {
		return string(r.Value)
	}
	return ""
}

// state returns the state of w and its rectangle on the root window.
func (x *x11Display) state(w xproto.Window, screen rect) (State, rect) {
	attrs, err := xproto.GetWindowAttributes(x.c, w).Reply()
	// InputOnly windows (KWin keeps one over the whole screen) draw nothing.
	if err != nil || attrs.MapState != xproto.MapStateViewable || attrs.Class == xproto.WindowClassInputOnly {
		return None, rect{}
	}
	fullscreen := false
	if r, err := xproto.GetProperty(x.c, false, w, x.atom.state, xproto.AtomAtom, 0, 64).Reply(); err == nil && r.Format == 32 {
		for i := 0; i+4 <= len(r.Value); i += 4 {
			switch xproto.Atom(xgb.Get32(r.Value[i:])) {
			case x.atom.hidden:
				return None, rect{}
			case x.atom.fullscreen:
				fullscreen = true
			}
		}
	}
	g, err := xproto.GetGeometry(x.c, xproto.Drawable(w)).Reply()
	if err != nil {
		return None, rect{}
	}
	pos, err := xproto.TranslateCoordinates(x.c, w, x.root, 0, 0).Reply()
	if err != nil {
		return None, rect{}
	}
	// Geometry excludes the X border; count it, as it is drawn on screen.
	bw := int(g.BorderWidth)
	r := rect{int(pos.DstX) - bw, int(pos.DstY) - bw, int(g.Width) + 2*bw, int(g.Height) + 2*bw}
	switch {
	case fullscreen || r.covers(screen):
		return Fullscreen, r
	case r.bigEnough():
		return Shown, r
	}
	return None, r
}

// Capture reads a region of the root window. A rootless Xwayland (KWin)
// keeps no contents in its root window (GetImage answers BadMatch), so the
// region is then read from the visible windows instead, the topmost full
// screen one first (a full screen game), then by size, until one can be
// read.
func (x *x11Display) Capture(r imgmatch.Region) (image.Image, error) {
	screen, err := x.screen()
	if err != nil {
		return nil, err
	}
	rootErr := errors.New("skipped")
	if !x.noRoot {
		var img image.Image
		if img, rootErr = x.getImage(x.root, r.Rect(screen.w, screen.h)); rootErr == nil {
			return img, nil
		}
	}
	errs := []string{fmt.Sprintf("root window: %v", rootErr)}
	cands := x.captureCandidates(screen)
	if len(cands) == 0 {
		return nil, fmt.Errorf("capture %s: %s; no visible X window to read instead (native Wayland windows cannot be read)", x.name, errs[0])
	}
	for _, c := range cands {
		// GetImage takes coordinates inside the window's border.
		w, h := c.r.w, c.r.h
		if g, err := xproto.GetGeometry(x.c, xproto.Drawable(c.w)).Reply(); err == nil {
			w, h = int(g.Width), int(g.Height)
		}
		img, err := x.getImage(c.w, r.Rect(w, h))
		if err == nil {
			return img, nil
		}
		if len(errs) < 4 {
			errs = append(errs, fmt.Sprintf("window %d: %v", c.w, err))
		}
	}
	return nil, fmt.Errorf("capture %s: %s", x.name, strings.Join(errs, "; "))
}

type candidate struct {
	w xproto.Window
	r rect
}

// captureCandidates lists the windows to capture when the root cannot be
// read: the full screen ones, topmost first, then the others, largest
// first.
func (x *x11Display) captureCandidates(screen rect) []candidate {
	var full, other []candidate
	ws := x.windows(true)
	for i := len(ws) - 1; i >= 0; i-- { // top first
		switch st, r := x.state(ws[i], screen); st {
		case Fullscreen:
			full = append(full, candidate{ws[i], r})
		case Shown:
			other = append(other, candidate{ws[i], r})
		}
	}
	sort.SliceStable(other, func(i, j int) bool { return other[i].r.area() > other[j].r.area() })
	return append(full, other...)
}

func (x *x11Display) getImage(w xproto.Window, r image.Rectangle) (image.Image, error) {
	if r.Empty() {
		return nil, errors.New("empty region")
	}
	reply, err := xproto.GetImage(x.c, xproto.ImageFormatZPixmap, xproto.Drawable(w),
		int16(r.Min.X), int16(r.Min.Y), uint16(r.Dx()), uint16(r.Dy()), 0xffffffff).Reply()
	if err != nil {
		return nil, err
	}
	if bpp := x.bpp[reply.Depth]; bpp != 32 || !x.lsb || (reply.Depth != 24 && reply.Depth != 32) {
		return nil, fmt.Errorf("unsupported pixel format: depth %d, %d bits per pixel", reply.Depth, x.bpp[reply.Depth])
	}
	stride := 4 * r.Dx()
	if len(reply.Data) < stride*r.Dy() {
		return nil, fmt.Errorf("short image: %d bytes for %dx%d", len(reply.Data), r.Dx(), r.Dy())
	}
	return bgrx(reply.Data, r.Dx(), r.Dy(), stride), nil
}
