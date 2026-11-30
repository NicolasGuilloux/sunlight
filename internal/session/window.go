package session

import "strings"

// Shared helpers of the platform window inspectors.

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

// bigEnough reports whether r can be a game window.
func (r rect) bigEnough() bool { return r.w >= minGameWindowW && r.h >= minGameWindowH }

// titleMatches reports whether a window title contains want
// (case-insensitive). An empty want matches nothing.
func titleMatches(title, want string) bool {
	return want != "" && strings.Contains(strings.ToLower(title), strings.ToLower(want))
}

// pidSet builds a lookup of q's processes.
func pidSet(pids []int) map[int]bool {
	m := make(map[int]bool, len(pids))
	for _, p := range pids {
		m[p] = true
	}
	return m
}
