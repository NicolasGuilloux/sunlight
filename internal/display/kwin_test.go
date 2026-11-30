package display

import (
	"bufio"
	"encoding/json"
	"os"
	"sort"
	"testing"
	"time"
)

const screenW, screenH = 1280, 720

func kwinSnap(active string, ws ...KWinWindow) KWinSnapshot {
	return KWinSnapshot{ScreenW: screenW, ScreenH: screenH, Windows: ws, Active: active}
}

var (
	kDesktop = KWinWindow{ID: "desk", PID: 10, Kind: "desktop", Ready: true, Opacity: 1, W: screenW, H: screenH}
	kDock    = KWinWindow{ID: "dock", PID: 10, Kind: "dock", Ready: true, Opacity: 1, Y: 658, W: screenW, H: 62}
	kGame    = KWinWindow{ID: "game", PID: 42, Kind: "normal", Fullscreen: true, Active: true, Ready: true, Opacity: 1, W: screenW, H: screenH}
)

func isKGame(w KWinWindow) bool { return w.PID == 42 }

func TestEvaluateKWin(t *testing.T) {
	unpainted := kGame
	unpainted.Ready = false
	hidden := kGame
	hidden.Hidden = true
	fading := kGame
	fading.Opacity = 0.5
	small := kGame
	small.W, small.H, small.Fullscreen = 800, 600, false
	big := kGame
	big.W, big.H = 2622, 1206 // still the size of the last stream's mode
	popup := KWinWindow{ID: "pop", PID: 10, Kind: "other", Ready: true, Opacity: 1, X: 907, Y: 603, W: 373, H: 63}
	popupUnpainted := popup
	popupUnpainted.Ready = false
	tests := []struct {
		name string
		s    KWinSnapshot
		want State
	}{
		{"painted, on top, active", kwinSnap("game", kDesktop, kDock, kGame), Fullscreen},
		// Silksong on Mewenn: mapped, full screen and active for KWin and
		// X11, no frame yet: KWin still shows the desktop and the panel.
		{"no frame yet", kwinSnap("game", kDesktop, kDock, unpainted), None},
		{"hidden", kwinSnap("game", kDesktop, hidden), None},
		{"fading in", kwinSnap("game", kDesktop, fading), Shown},
		{"not active", kwinSnap("desk", kDesktop, kGame), Shown},
		{"panel above", kwinSnap("game", kDesktop, kGame, kDock), Shown},
		{"popup above", kwinSnap("game", kDesktop, kGame, popup), Shown},
		{"unpainted popup above", kwinSnap("game", kDesktop, kGame, popupUnpainted), Fullscreen},
		{"windowed", kwinSnap("game", kDesktop, kDock, small), Shown},
		{"other mode's size", kwinSnap("game", kDesktop, big), Shown},
		{"no game window", kwinSnap("desk", kDesktop, kDock), None},
	}
	for _, tt := range tests {
		if got, _ := EvaluateKWin(tt.s, isKGame); got != tt.want {
			t.Errorf("%s: got %v, want %v", tt.name, got, tt.want)
		}
	}
}

// A window that was shown, went away and came back between two looks (a
// game recreating its window) counts as not shown, so the debounce starts
// again.
func TestWorstKWin(t *testing.T) {
	full := kwinSnap("game", kDesktop, kDock, kGame)
	gone := kwinSnap("desk", kDesktop, kDock)
	if got := worstKWin([]KWinSnapshot{full, gone, full}, isKGame); got != None {
		t.Errorf("blip: got %v, want none", got)
	}
	if got := worstKWin([]KWinSnapshot{full, full}, isKGame); got != Fullscreen {
		t.Errorf("steady: got %v, want fullscreen", got)
	}
}

func TestCombine(t *testing.T) {
	m := newMatcher(Query{PIDs: []int{42}})
	xGame := Snapshot{ScreenW: screenW, ScreenH: screenH, ActiveKnown: true, Active: 7,
		Windows: []Window{{ID: 7, PID: 42, Viewable: true, W: screenW, H: screenH}}}
	unpainted := kGame
	unpainted.Ready = false
	if got := combine(xGame, nil, m); got != Fullscreen {
		t.Errorf("X only: got %v", got)
	}
	if got := combine(xGame, []KWinSnapshot{kwinSnap("game", kDesktop, unpainted)}, m); got != None {
		t.Errorf("KWin has no frame: got %v, want none", got)
	}
	if got := combine(xGame, []KWinSnapshot{kwinSnap("game", kDesktop, kGame)}, m); got != Fullscreen {
		t.Errorf("both: got %v", got)
	}
	// A native Wayland game has no X window: KWin alone tells.
	xNone := Snapshot{ScreenW: screenW, ScreenH: screenH, ActiveKnown: true}
	if got := combine(xNone, []KWinSnapshot{kwinSnap("game", kDesktop, kGame)}, m); got != Fullscreen {
		t.Errorf("Wayland game: got %v", got)
	}
}

// TestSilksongReplay replays `sunlight windows -watch` recorded on Mewenn
// (KWin 6.7, rootless Xwayland, 2026-12-01) during a Silksong launch. The
// X11 stack had the game's window viewable, covering the screen and focused
// at 00:35:45.847, but KWin received its first frame only at 00:35:46.666:
// in between the stream showed the desktop and the panel. With the default
// 750 ms debounce, the X11 checks alone could pass before that first frame
// (the iOS QA saw 1.5 s of desktop after game.ready on another launch).
func TestSilksongReplay(t *testing.T) {
	type event struct {
		at   string
		x    *Snapshot
		kwin *KWinSnapshot
	}
	f, err := os.Open("testdata/silksong-kwin-20261201.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var events []event
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var line struct {
			Time string        `json:"time"`
			KWin *KWinSnapshot `json:"kwin"`
			Snapshot
		}
		if err := json.Unmarshal(sc.Bytes(), &line); err != nil {
			t.Fatal(err)
		}
		e := event{at: line.Time, kwin: line.KWin}
		if line.KWin == nil {
			s := line.Snapshot
			e.x = &s
		}
		events = append(events, e)
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].at < events[j].at })

	m := newMatcher(Query{PIDs: []int{579158}})
	var x *Snapshot
	var lastK *KWinSnapshot
	var pending []KWinSnapshot
	firstX, firstBoth := "", ""
	for _, e := range events {
		if e.kwin != nil {
			pending = append(pending, *e.kwin)
			lastK = e.kwin
		}
		if e.x != nil {
			x = e.x
		}
		if x == nil || lastK == nil {
			continue
		}
		if len(pending) == 0 {
			pending = []KWinSnapshot{*lastK}
		}
		if firstX == "" && combine(*x, nil, m) == Fullscreen {
			firstX = e.at
		}
		if firstBoth == "" && combine(*x, pending, m) == Fullscreen {
			firstBoth = e.at
		}
		pending = nil
	}
	if firstX != "00:35:45.847" {
		t.Errorf("X11 alone: full screen at %q, want 00:35:45.847", firstX)
	}
	if firstBoth != "00:35:46.666" {
		t.Errorf("with KWin: full screen at %q, want 00:35:46.666 (the first frame)", firstBoth)
	}
	parse := func(s string) time.Time { tm, _ := time.Parse("15:04:05.000", s); return tm }
	if gap := parse(firstBoth).Sub(parse(firstX)); gap <= 750*time.Millisecond {
		t.Errorf("gap %v: the recording should show a gap longer than the default debounce", gap)
	}
}
