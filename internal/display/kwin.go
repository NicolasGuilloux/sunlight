package display

import "time"

// KWinWindow is one window as KWin, the compositor, sees it. On KDE's
// Wayland session the X11 window stack only tells what Xwayland was asked
// to do: a game's window can be mapped, on top and focused there while
// KWin still shows the desktop, because it has not received the window's
// first frame yet (Silksong on Mewenn, 2026-11-30: 1.5 s of desktop after
// the X probes passed). Ready is that first frame.
type KWinWindow struct {
	// ID is KWin's internal id (KWin 6 does not give scripts the X11 id:
	// windows are matched by PID and title, as on X).
	ID    string `json:"id"`
	PID   int    `json:"pid,omitempty"`
	Title string `json:"title,omitempty"`
	Class string `json:"class,omitempty"`
	// Kind is normal, dialog, desktop, dock, notification, osd or other.
	Kind       string `json:"kind,omitempty"`
	Fullscreen bool   `json:"fullscreen,omitempty"`
	Active     bool   `json:"active,omitempty"`
	// Ready: KWin has the window's contents and paints it (its
	// readyForPainting changed, or a frame damaged it; windows that were
	// there before the watch started count as ready). Hidden: KWin does
	// not show it, Minimized one case.
	Ready     bool    `json:"ready"`
	Hidden    bool    `json:"hidden,omitempty"`
	Minimized bool    `json:"minimized,omitempty"`
	Opacity   float64 `json:"opacity"`
	X         int     `json:"x"`
	Y         int     `json:"y"`
	W         int     `json:"w"`
	H         int     `json:"h"`
}

func (w KWinWindow) rect() rect { return rect{w.X, w.Y, w.W, w.H} }

// painted: on screen as far as KWin tells.
func (w KWinWindow) painted() bool {
	return w.Ready && !w.Hidden && !w.Minimized && w.Opacity > 0.01
}

// KWinSnapshot is KWin's window stack at one moment.
type KWinSnapshot struct {
	Time time.Time `json:"time,omitzero"`
	// Screen is the area of all outputs.
	ScreenX int `json:"screen_x"`
	ScreenY int `json:"screen_y"`
	ScreenW int `json:"screen_w"`
	ScreenH int `json:"screen_h"`
	// Windows are bottom to top (stacking order).
	Windows []KWinWindow `json:"windows"`
	// Active is the ID of the focused window, empty when none.
	Active string `json:"active,omitempty"`
}

// minCover is the smallest painted window of another program that counts
// as covering the game: KWin lists what it draws, so a panel (62 px high)
// or a notification popup shows over the game, unlike the X11 helper
// windows Evaluate skips.
const minCover = 32

// opaque is the opacity under which a window counts as see-through
// (fading in, or translucent): the desktop shows through it.
const opaque = 0.99

// EvaluateKWin is Evaluate on KWin's stack. A window of the game is full
// screen when KWin paints it (Ready, not hidden, opaque), it covers the
// screen without being much larger, no painted window of another program
// (at least minCover pixels wide and high, the desktop aside) is above it, and a window of the game is the
// active one. Shown: painted and big enough.
func EvaluateKWin(s KWinSnapshot, match func(KWinWindow) bool) (State, *KWinWindow) {
	screen := rect{s.ScreenX, s.ScreenY, s.ScreenW, s.ScreenH}
	activeOK := false
	for _, w := range s.Windows {
		if w.ID == s.Active && s.Active != "" && match(w) {
			activeOK = true
			break
		}
	}
	best, bestWin := None, (*KWinWindow)(nil)
	covered := false
	for i := len(s.Windows) - 1; i >= 0; i-- {
		w := s.Windows[i]
		if !w.painted() {
			continue
		}
		r := w.rect()
		if !match(w) {
			if w.Kind != "desktop" && r.w >= minCover && r.h >= minCover && r.intersects(screen) {
				covered = true
			}
			continue
		}
		if r.covers(screen) && r.w <= screen.w+oversize && r.h <= screen.h+oversize &&
			!covered && activeOK && w.Opacity >= opaque {
			win := w
			return Fullscreen, &win
		}
		if r.bigEnough() && best < Shown {
			win := w
			best, bestWin = Shown, &win
		}
	}
	return best, bestWin
}

// worstKWin is the lowest state over snaps: a game window that stopped
// being shown between two looks (a Unity game recreating its window)
// counts as not shown, so the debounce starts again.
func worstKWin(snaps []KWinSnapshot, match func(KWinWindow) bool) State {
	worst := Fullscreen
	for _, s := range snaps {
		if st, _ := EvaluateKWin(s, match); st < worst {
			worst = st
		}
	}
	return worst
}

// combine is the state of the game's windows from the X stack and, when
// KWin is followed (kwin non-nil), the KWin snapshots received since the
// last look. KWin caps the X state: Xwayland maps, raises and focuses a
// window before KWin shows it. A game without any X window (a native
// Wayland one) gets KWin's state alone.
func combine(x Snapshot, kwin []KWinSnapshot, m matcher) State {
	match := func(w Window) bool { return m.match(w.PID, func() string { return w.Title }) }
	st, _ := Evaluate(x, match)
	if kwin == nil {
		return st
	}
	kst := worstKWin(kwin, func(w KWinWindow) bool { return m.match(w.PID, func() string { return w.Title }) })
	for _, w := range x.Windows {
		if match(w) {
			return min(st, kst)
		}
	}
	return kst
}
