// Package display looks at the screen the games are shown on: which
// windows the game has and whether one is full screen, and what a region
// of the screen looks like (the ready probes, and the web UI's reference
// image capture). X11 on Linux (DISPLAY, or the only X server found), GDI
// and user32 on Windows; nothing elsewhere.
package display

import (
	"errors"
	"image"
	"regexp"

	"github.com/NicolasGuilloux/sunlight/internal/imgmatch"
)

// State is what Windows saw of the game's windows.
type State int

const (
	None       State = iota // no visible window of the game
	Shown                   // a visible window, not full screen
	Fullscreen              // a window covering its display (and focused, where that can be told)
)

func (s State) String() string {
	switch s {
	case Shown:
		return "shown"
	case Fullscreen:
		return "fullscreen"
	}
	return "none"
}

// Query says which windows count. Without AnyOwner, the windows of PIDs
// whose title matches Title (when set); with AnyOwner, every window whose
// title matches Title.
type Query struct {
	PIDs     []int
	Title    *regexp.Regexp
	AnyOwner bool
}

// Display is an open screen.
type Display interface {
	// Windows returns the best state among the windows of q.
	Windows(q Query) (State, error)
	// Capture returns the pixels of a region of the screen.
	Capture(r imgmatch.Region) (image.Image, error)
	Close() error
}

// ErrNoDisplay: no screen can be inspected here (no X server, unsupported
// platform).
var ErrNoDisplay = errors.New("no display to inspect")

// Open connects to the screen.
func Open() (Display, error) { return open() }

// matcher decides whether a window belongs to q.
type matcher struct {
	q    Query
	pids map[int]bool
}

func newMatcher(q Query) matcher {
	m := matcher{q: q, pids: make(map[int]bool, len(q.PIDs))}
	for _, p := range q.PIDs {
		m.pids[p] = true
	}
	return m
}

// empty: nothing can match (no process and no title to look for).
func (m matcher) empty() bool {
	if m.q.AnyOwner {
		return m.q.Title == nil
	}
	return len(m.pids) == 0
}

// match reports whether the window of pid with title (read lazily) counts.
func (m matcher) match(pid int, title func() string) bool {
	if m.q.AnyOwner {
		return m.q.Title != nil && m.q.Title.MatchString(title())
	}
	if !m.pids[pid] {
		return false
	}
	return m.q.Title == nil || m.q.Title.MatchString(title())
}

// minGameWindow is the smallest window taken for a game window: games and
// their launchers own tiny or off-screen helper windows (input, IME,
// 1x1 Wine windows) that must not count as "shown".
const minGameWindowW, minGameWindowH = 160, 120

// rect is a window or display area, in pixels.
type rect struct{ x, y, w, h int }

// covers reports whether r covers all of screen (borderless full screen
// windows are as large as the display, or larger).
func (r rect) covers(screen rect) bool {
	return screen.w > 0 && screen.h > 0 &&
		r.x <= screen.x && r.y <= screen.y &&
		r.x+r.w >= screen.x+screen.w && r.y+r.h >= screen.y+screen.h
}

// intersects reports whether r and o overlap.
func (r rect) intersects(o rect) bool {
	return r.x < o.x+o.w && o.x < r.x+r.w && r.y < o.y+o.h && o.y < r.y+r.h
}

// bigEnough reports whether r can be a game window.
func (r rect) bigEnough() bool { return r.w >= minGameWindowW && r.h >= minGameWindowH }

func (r rect) area() int { return r.w * r.h }

// bgrx converts 32-bit little-endian BGRX/BGRA rows (X11 ZPixmap, GDI
// DIBs) to an RGBA image. stride is the length of a row in bytes.
func bgrx(data []byte, w, h, stride int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		src := data[y*stride:]
		dst := img.Pix[y*img.Stride:]
		for x := 0; x < w; x++ {
			dst[4*x], dst[4*x+1], dst[4*x+2], dst[4*x+3] = src[4*x+2], src[4*x+1], src[4*x], 255
		}
	}
	return img
}
