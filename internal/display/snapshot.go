package display

// Window is one top-level window as the window system sees it.
type Window struct {
	ID    uint32 `json:"id"`
	PID   int    `json:"pid,omitempty"`
	Title string `json:"title,omitempty"`
	// Viewable: mapped, with every ancestor mapped (X11 map state
	// Viewable). InputOnly windows draw nothing (KWin keeps one over the
	// screen). Hidden: minimized (_NET_WM_STATE_HIDDEN).
	Viewable  bool `json:"viewable"`
	InputOnly bool `json:"input_only,omitempty"`
	Hidden    bool `json:"hidden,omitempty"`
	// FullscreenHint: _NET_WM_STATE_FULLSCREEN is set. Only a hint: the
	// window may not be resized, mapped or on top yet.
	FullscreenHint bool `json:"fullscreen_hint,omitempty"`
	// X, Y, W, H: the rectangle on the root window, border included.
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

func (w Window) rect() rect { return rect{w.X, w.Y, w.W, w.H} }

// visible: drawn on screen as far as the window system tells.
func (w Window) visible() bool { return w.Viewable && !w.InputOnly && !w.Hidden }

// Snapshot is the window stack at one moment.
type Snapshot struct {
	ScreenW int `json:"screen_w"`
	ScreenH int `json:"screen_h"`
	// Windows are bottom to top (stacking order).
	Windows []Window `json:"windows"`
	// Active is the focused window (_NET_ACTIVE_WINDOW). ActiveKnown is
	// false without a window manager that publishes it; Active 0 with
	// ActiveKnown means no X window has the focus (KWin: a Wayland window,
	// such as the desktop or the panel, has it).
	Active      uint32 `json:"active"`
	ActiveKnown bool   `json:"active_known"`
}

// oversize is how much larger than the screen a full screen window may be
// (borders, rounding): a window much larger still has the size of another
// resolution (a game restoring its last mode after the display changed) and
// is not shown as it will be.
const oversize = 16

// Evaluate returns the state of the windows that match, and the window that
// gave it. A window is full screen only when it is visible (viewable, not
// InputOnly, not minimized), covers the screen without being much larger
// than it, is the topmost visible window that is big enough to be seen,
// and, when the window manager says which window has the focus, has it (or
// another window of the game has it). A fullscreen hint alone is not
// enough: it is set before the window is resized, mapped or raised, while
// the desktop still shows (Silksong on Mewenn, 2026-11-30).
func Evaluate(s Snapshot, match func(Window) bool) (State, *Window) {
	screen := rect{0, 0, s.ScreenW, s.ScreenH}
	activeOK := !s.ActiveKnown
	if s.ActiveKnown && s.Active != 0 {
		for _, w := range s.Windows {
			if w.ID == s.Active && match(w) {
				activeOK = true
				break
			}
		}
	}
	best, bestWin := None, (*Window)(nil)
	covered := false // a visible window of another program is above
	for i := len(s.Windows) - 1; i >= 0; i-- {
		w := s.Windows[i]
		if !w.visible() {
			continue
		}
		r := w.rect()
		if !match(w) {
			if r.bigEnough() && r.intersects(screen) {
				covered = true
			}
			continue
		}
		if r.covers(screen) && r.w <= screen.w+oversize && r.h <= screen.h+oversize && !covered && activeOK {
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

// Inspector is a Display that can list its whole window stack (X11).
type Inspector interface {
	Snapshot() (Snapshot, error)
}

// KWinInspector is a Display that also follows KWin's own stack (KDE
// Wayland). KWin returns the snapshots received since the last call, or
// the current one when nothing changed.
type KWinInspector interface {
	KWin() ([]KWinSnapshot, error)
}

// Follower is a Display that follows the compositor (KWin) and should start
// before the game opens its first window (Follow), so that window is seen
// from its creation.
type Follower interface {
	Follow()
	// Compositor says where the window states come from (debug).
	Compositor() string
}
