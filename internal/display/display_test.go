package display

import (
	"regexp"
	"testing"
)

func TestRectHelpers(t *testing.T) {
	screen := rect{0, 0, 1920, 1080}
	for _, c := range []struct {
		r    rect
		want bool
	}{
		{rect{0, 0, 1920, 1080}, true},
		{rect{-8, -31, 1936, 1119}, true}, // decorations off screen
		{rect{0, 0, 1920, 1050}, false},   // maximized under a panel
		{rect{100, 100, 1280, 720}, false},
	} {
		if got := c.r.covers(screen); got != c.want {
			t.Errorf("%+v covers: %v", c.r, got)
		}
	}
	if (rect{0, 0, 1, 1}).bigEnough() || !(rect{0, 0, 640, 360}).bigEnough() {
		t.Error("bigEnough")
	}
}

func TestMatcher(t *testing.T) {
	title := func(s string) func() string { return func() string { return s } }
	game := newMatcher(Query{PIDs: []int{10, 11}})
	if !game.match(10, title("x")) || game.match(12, title("x")) || game.empty() {
		t.Error("pids")
	}
	titled := newMatcher(Query{PIDs: []int{10}, Title: regexp.MustCompile("^Game$")})
	if titled.match(10, title("Game launcher")) || !titled.match(10, title("Game")) || titled.match(11, title("Game")) {
		t.Error("pids and title")
	}
	anyOwner := newMatcher(Query{Title: regexp.MustCompile("(?i)big picture"), AnyOwner: true})
	if !anyOwner.match(999, title("Steam Big Picture Mode")) || anyOwner.match(999, title("Steam")) || anyOwner.empty() {
		t.Error("any owner")
	}
	if !newMatcher(Query{}).empty() || !newMatcher(Query{AnyOwner: true}).empty() {
		t.Error("empty")
	}
}

func TestBGRX(t *testing.T) {
	data := []byte{1, 2, 3, 0, 10, 20, 30, 0, 0, 0, 0, 0} // 2 pixels + padding
	img := bgrx(data, 2, 1, 12)
	if img.Pix[0] != 3 || img.Pix[1] != 2 || img.Pix[2] != 1 || img.Pix[3] != 255 || img.Pix[4] != 30 {
		t.Errorf("pix %v", img.Pix)
	}
}
