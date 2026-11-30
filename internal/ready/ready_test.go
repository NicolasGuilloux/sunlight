package ready

import (
	"context"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/display"
	"github.com/NicolasGuilloux/sunlight/internal/imgmatch"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

func pattern(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := uint8((x*7 + y*3) % 256)
			if x > w/3 && x < w/2 && y > h/3 && y < h/2 {
				v = 255
			}
			img.Set(x, y, color.RGBA{v, v / 2, 255 - v, 255})
		}
	}
	return img
}

type fakeDisplay struct {
	img   image.Image
	state display.State
}

func (d *fakeDisplay) Windows(q display.Query) (display.State, error) { return d.state, nil }
func (d *fakeDisplay) Capture(r imgmatch.Region) (image.Image, error) { return Crop(d.img, r), nil }
func (d *fakeDisplay) Close() error                                   { return nil }

func TestPath(t *testing.T) {
	s := &Store{Dir: "/data/ready"}
	for _, ok := range []string{"steam-570-0a1b2c3d.png", "a.png", "/abs/menu.png"} {
		if _, err := s.Path(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"../x.png", "Menu.png", "x.jpg", "a/b.png", "", ".png"} {
		if _, err := s.Path(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestSaveLoadPrepare(t *testing.T) {
	s := &Store{Dir: filepath.Join(t.TempDir(), "ready")}
	name, err := s.Save("Steam", "Half-Life 2", pattern(1600, 900))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(name, "steam-half-life-2-") {
		t.Errorf("name %s", name)
	}
	img, err := s.Load(name)
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != MaxReferenceSide || b.Dy() != 360 {
		t.Errorf("stored %v, want shrunk to %d", b, MaxReferenceSide)
	}
	if err := s.Check(provider.ReadyConfig{Probes: []provider.ReadyProbe{{Type: "image", Image: name}}}); err != nil {
		t.Error(err)
	}
	if err := s.Check(provider.ReadyConfig{Probes: []provider.ReadyProbe{{Type: "image", Image: "gone.png"}}}); err == nil {
		t.Error("missing image accepted")
	}

	plan := &provider.LaunchPlan{Provider: "steam", GameID: "220", Ready: provider.ReadyConfig{Probes: []provider.ReadyProbe{
		{Type: "image", Image: name}, {Type: "image", Image: "gone.png"}, {Type: "fullscreen"},
	}}}
	s.Prepare(plan)
	p := plan.Ready.Probes
	if p[0].Template == nil || !p[0].Template.Valid() || p[1].Template != nil || p[2].Template != nil {
		t.Fatalf("templates %+v", p)
	}
	// The template matches the full-size screen it came from.
	if sc := imgmatch.Score(*p[0].Template, imgmatch.Reduce(pattern(1600, 900), image.Rect(0, 0, 1600, 900), p[0].Template.W, p[0].Template.H)); sc < 0.98 {
		t.Errorf("template score %.3f", sc)
	}
}

func TestCropShrink(t *testing.T) {
	img := pattern(1000, 500)
	c := Crop(img, imgmatch.Region{X: 0.5, Y: 0.5, W: 0.25, H: 0.5})
	if b := c.Bounds(); b.Dx() != 250 || b.Dy() != 250 {
		t.Errorf("crop %v", b)
	}
	if b := Crop(img, imgmatch.Region{}).Bounds(); b.Dx() != 1000 {
		t.Errorf("whole crop %v", b)
	}
	if b := Shrink(img, 100).Bounds(); b.Dx() != 100 || b.Dy() != 50 {
		t.Errorf("shrink %v", b)
	}
	if Shrink(img, 2000) != img {
		t.Error("small images are kept")
	}
}

func TestTest(t *testing.T) {
	dir := t.TempDir()
	s := &Store{Dir: dir}
	screen := pattern(1280, 720)
	region := &imgmatch.Region{X: 0.25, Y: 0.25, W: 0.5, H: 0.5}
	name, _ := s.Save("emu", "oot", Crop(screen, *region))
	logf := filepath.Join(dir, "game.log")
	os.WriteFile(logf, []byte("boot\r\nmain menu reached\n"), 0o600)
	probes := []provider.ReadyProbe{
		{Type: "image", Image: name, Region: region},
		{Type: "log", Path: logf, Pattern: "^main menu"},
		{Type: "log", Path: logf, Pattern: "never"},
		{Type: "fullscreen"},
		{Type: "fullscreen", Owner: "any", Title: "Big Picture"},
	}
	if runtime.GOOS != "windows" {
		probes = append(probes, provider.ReadyProbe{Type: "command", Command: "true"},
			provider.ReadyProbe{Type: "command", Command: "echo nope; exit 3", Shell: true})
	}
	d := &fakeDisplay{img: screen, state: display.Fullscreen}
	res := s.Test(context.Background(), provider.ReadyConfig{Probes: probes}, d, nil)
	want := []bool{true, true, false, false, true, true, false}
	for i, r := range res {
		if r.Matched != want[i] {
			t.Errorf("probe %d (%s): %+v", i, r.Type, r)
		}
	}
	if res[0].Score == nil || *res[0].Score < 0.98 || res[0].Threshold != provider.DefaultImageThreshold {
		t.Errorf("image %+v", res[0])
	}
	if res[3].Note == "" {
		t.Errorf("game fullscreen probe: %+v", res[3])
	}
	if len(res) > 6 && !strings.Contains(res[6].Error, "nope") {
		t.Errorf("command output: %+v", res[6])
	}

	// Another screen: the image no longer matches.
	d.img = image.NewRGBA(image.Rect(0, 0, 1280, 720))
	if r := s.Test(context.Background(), provider.ReadyConfig{Probes: probes[:1]}, d, nil); r[0].Matched || r[0].Score == nil {
		t.Errorf("black screen %+v", r[0])
	}
}
