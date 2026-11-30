package display

import "testing"

const game = 4242

func isGame(w Window) bool { return w.PID == game }

func TestEvaluate(t *testing.T) {
	full := Window{ID: 10, PID: game, Title: "Hollow Knight Silksong", Viewable: true, W: 1280, H: 720}
	for _, tc := range []struct {
		name string
		s    Snapshot
		want State
	}{
		{"full screen, focused, on top", Snapshot{ScreenW: 1280, ScreenH: 720, Windows: []Window{full}, Active: 10, ActiveKnown: true}, Fullscreen},
		{"no window manager focus info", Snapshot{ScreenW: 1280, ScreenH: 720, Windows: []Window{full}}, Fullscreen},
		{"fullscreen hint only, not resized yet", Snapshot{ScreenW: 1280, ScreenH: 720, Active: 10, ActiveKnown: true,
			Windows: []Window{{ID: 10, PID: game, Viewable: true, FullscreenHint: true, W: 640, H: 480}}}, Shown},
		{"hint on an unmapped window", Snapshot{ScreenW: 1280, ScreenH: 720, Active: 10, ActiveKnown: true,
			Windows: []Window{{ID: 10, PID: game, FullscreenHint: true, W: 1280, H: 720}}}, None},
		{"still the size of the previous stream", Snapshot{ScreenW: 1280, ScreenH: 720, Active: 10, ActiveKnown: true,
			Windows: []Window{{ID: 10, PID: game, Viewable: true, FullscreenHint: true, W: 2622, H: 1206}}}, Shown},
		{"desktop focused (KWin's own window active)", Snapshot{ScreenW: 1280, ScreenH: 720, Windows: []Window{full}, Active: 0x200000, ActiveKnown: true}, Shown},
		{"no X window focused", Snapshot{ScreenW: 1280, ScreenH: 720, Windows: []Window{full}, Active: 0, ActiveKnown: true}, Shown},
		{"another program's window on top", Snapshot{ScreenW: 1280, ScreenH: 720, Active: 10, ActiveKnown: true,
			Windows: []Window{full, {ID: 20, PID: 99, Viewable: true, X: 300, Y: 200, W: 600, H: 300}}}, Shown},
		{"small helper on top does not count", Snapshot{ScreenW: 1280, ScreenH: 720, Active: 10, ActiveKnown: true,
			Windows: []Window{full, {ID: 20, PID: 99, Viewable: true, W: 1, H: 1}}}, Fullscreen},
		{"InputOnly over the screen does not count", Snapshot{ScreenW: 1280, ScreenH: 720, Active: 10, ActiveKnown: true,
			Windows: []Window{full, {ID: 20, PID: 99, Viewable: true, InputOnly: true, W: 1280, H: 720}}}, Fullscreen},
		{"another game window focused", Snapshot{ScreenW: 1280, ScreenH: 720, Active: 11, ActiveKnown: true,
			Windows: []Window{full, {ID: 11, PID: game, W: 10, H: 10}}}, Fullscreen},
		{"minimized", Snapshot{ScreenW: 1280, ScreenH: 720, Active: 10, ActiveKnown: true,
			Windows: []Window{{ID: 10, PID: game, Viewable: true, Hidden: true, W: 1280, H: 720}}}, None},
	} {
		if got, _ := Evaluate(tc.s, isGame); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}
