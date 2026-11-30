package session

import (
	"fmt"
	"io"
	"log"
	"os"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
)

func init() {
	// xgb logs connection problems to stderr; the runner reports them itself.
	xgb.Logger = log.New(io.Discard, "", 0)
}

// x11Inspector looks at the windows of the X display the runner runs on
// (DISPLAY, which Sunshine passes to its apps; steam-headless runs Xorg).
// It speaks the X11 protocol directly (no xprop, xdotool or libX11).
//
// A window belongs to the game when its _NET_WM_PID is one of the game's
// processes (SDL, GTK, Qt, Wine and Proton set it), or when its title
// matches the plan's WindowTitle. It is full screen when its
// _NET_WM_STATE holds _NET_WM_STATE_FULLSCREEN, or when it covers the root
// window (borderless full screen). Hidden (minimized) and unmapped windows
// are skipped.
type x11Inspector struct {
	c    *xgb.Conn
	root xproto.Window
	atom struct {
		clientList, pid, state, fullscreen, hidden, name, utf8 xproto.Atom
	}
}

func newPlatformInspector() (WindowInspector, error) {
	if os.Getenv("DISPLAY") == "" {
		return nil, fmt.Errorf("%w: DISPLAY is not set", errNoDisplay)
	}
	c, err := xgb.NewConn()
	if err != nil {
		return nil, fmt.Errorf("%w: X display %s: %v", errNoDisplay, os.Getenv("DISPLAY"), err)
	}
	x := &x11Inspector{c: c, root: xproto.Setup(c).DefaultScreen(c).Root}
	for _, a := range []struct {
		p    *xproto.Atom
		name string
	}{
		{&x.atom.clientList, "_NET_CLIENT_LIST"},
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

func (x *x11Inspector) Close() error { x.c.Close(); return nil }

// Inspect returns the best state among the game's windows.
func (x *x11Inspector) Inspect(q WindowQuery) (WindowState, error) {
	rg, err := xproto.GetGeometry(x.c, xproto.Drawable(x.root)).Reply()
	if err != nil {
		return WindowNone, fmt.Errorf("root window: %w", err)
	}
	// The display size changes with each stream (Sunshine / steam-headless
	// follow the client's resolution): read it every time.
	screen := rect{0, 0, int(rg.Width), int(rg.Height)}
	pids := pidSet(q.PIDs)
	best := WindowNone
	for _, w := range x.windows() {
		if !x.belongs(w, pids, q.Title) {
			continue
		}
		st := x.state(w, screen)
		if st == WindowFullscreen {
			return st, nil
		}
		if st > best {
			best = st
		}
	}
	return best, nil
}

// windows lists the top-level client windows: the window manager's
// _NET_CLIENT_LIST, or without one the children of the root and their
// children (frames of a window manager without EWMH).
func (x *x11Inspector) windows() []xproto.Window {
	if r, err := xproto.GetProperty(x.c, false, x.root, x.atom.clientList, xproto.AtomWindow, 0, 4096).Reply(); err == nil && r.Format == 32 && r.ValueLen > 0 {
		out := make([]xproto.Window, 0, r.ValueLen)
		for i := 0; i+4 <= len(r.Value) && len(out) < int(r.ValueLen); i += 4 {
			out = append(out, xproto.Window(xgb.Get32(r.Value[i:])))
		}
		return out
	}
	tree, err := xproto.QueryTree(x.c, x.root).Reply()
	if err != nil {
		return nil
	}
	out := append([]xproto.Window(nil), tree.Children...)
	for _, w := range tree.Children {
		if sub, err := xproto.QueryTree(x.c, w).Reply(); err == nil {
			out = append(out, sub.Children...)
		}
	}
	return out
}

func (x *x11Inspector) belongs(w xproto.Window, pids map[int]bool, title string) bool {
	if len(pids) > 0 {
		if r, err := xproto.GetProperty(x.c, false, w, x.atom.pid, xproto.AtomCardinal, 0, 1).Reply(); err == nil && r.Format == 32 && len(r.Value) >= 4 {
			if pids[int(xgb.Get32(r.Value))] {
				return true
			}
		}
	}
	if title == "" {
		return false
	}
	return titleMatches(x.title(w), title)
}

func (x *x11Inspector) title(w xproto.Window) string {
	if r, err := xproto.GetProperty(x.c, false, w, x.atom.name, x.atom.utf8, 0, 256).Reply(); err == nil && len(r.Value) > 0 {
		return string(r.Value)
	}
	if r, err := xproto.GetProperty(x.c, false, w, xproto.AtomWmName, xproto.GetPropertyTypeAny, 0, 256).Reply(); err == nil {
		return string(r.Value)
	}
	return ""
}

func (x *x11Inspector) state(w xproto.Window, screen rect) WindowState {
	attrs, err := xproto.GetWindowAttributes(x.c, w).Reply()
	if err != nil || attrs.MapState != xproto.MapStateViewable {
		return WindowNone
	}
	fullscreen := false
	if r, err := xproto.GetProperty(x.c, false, w, x.atom.state, xproto.AtomAtom, 0, 64).Reply(); err == nil && r.Format == 32 {
		for i := 0; i+4 <= len(r.Value); i += 4 {
			switch xproto.Atom(xgb.Get32(r.Value[i:])) {
			case x.atom.hidden:
				return WindowNone
			case x.atom.fullscreen:
				fullscreen = true
			}
		}
	}
	g, err := xproto.GetGeometry(x.c, xproto.Drawable(w)).Reply()
	if err != nil {
		return WindowNone
	}
	pos, err := xproto.TranslateCoordinates(x.c, w, x.root, 0, 0).Reply()
	if err != nil {
		return WindowNone
	}
	// Geometry excludes the X border; count it, as it is drawn on screen.
	bw := int(g.BorderWidth)
	r := rect{int(pos.DstX) - bw, int(pos.DstY) - bw, int(g.Width) + 2*bw, int(g.Height) + 2*bw}
	switch {
	case fullscreen || r.covers(screen):
		return WindowFullscreen
	case r.bigEnough():
		return WindowShown
	}
	return WindowNone
}
