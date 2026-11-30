package imgmatch

import (
	"image"
	"image/color"
	"math"
	"testing"
)

// menu draws a synthetic "title screen": a gradient with a bright banner
// and a few dark blocks (text).
func menu(w, h int, gain, offset float64) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := 40 + 80*float64(y)/float64(h)
			if y > h/5 && y < h/3 {
				v = 220
			}
			if (x/(w/10))%2 == 0 && y > h/2 && y < h/2+h/12 {
				v = 15
			}
			v = math.Min(255, math.Max(0, v*gain+offset))
			img.Set(x, y, color.RGBA{uint8(v), uint8(v * 0.9), uint8(v * 0.8), 255})
		}
	}
	return img
}

func TestTemplateSize(t *testing.T) {
	for _, c := range []struct{ w, h, ww, wh int }{
		{1920, 1080, 64, 36}, {300, 900, 21, 64}, {40, 20, 40, 20}, {0, 10, 0, 0},
	} {
		if w, h := TemplateSize(c.w, c.h); w != c.ww || h != c.wh {
			t.Errorf("%dx%d: %dx%d", c.w, c.h, w, h)
		}
	}
}

func TestMatchSameScreenAtAnotherResolutionAndBrightness(t *testing.T) {
	ref := Template(menu(1280, 720, 1, 0))
	if s := Match(ref, menu(1280, 720, 1, 0)); s < 0.99 {
		t.Errorf("identical: %.3f", s)
	}
	// The stream at 4K, dimmer (HDR tone mapping): still the same screen.
	if s := Match(ref, menu(3840, 2160, 0.8, 10)); s < 0.95 {
		t.Errorf("4K dimmer: %.3f", s)
	}
}

func TestMatchDifferentScreen(t *testing.T) {
	ref := Template(menu(1280, 720, 1, 0))
	// Another screen: same colors, banner and text moved.
	other := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	src := menu(1280, 720, 1, 0)
	for y := 0; y < 720; y++ {
		for x := 0; x < 1280; x++ {
			other.Set(x, y, src.At(x, 719-y))
		}
	}
	if s := Match(ref, other); s > 0.5 {
		t.Errorf("flipped screen: %.3f", s)
	}
	black := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	if s := Match(ref, black); s != 0 {
		t.Errorf("black screen vs textured reference: %.3f", s)
	}
}

func TestFlatReference(t *testing.T) {
	flat := func(v uint8) *image.Gray {
		g := image.NewGray(image.Rect(0, 0, 100, 50))
		for i := range g.Pix {
			g.Pix[i] = v
		}
		return g
	}
	ref := Template(flat(10))
	if s := Match(ref, flat(12)); s < 0.95 {
		t.Errorf("same flat screen: %.3f", s)
	}
	if s := Match(ref, flat(200)); s != 0 {
		t.Errorf("other flat screen: %.3f", s)
	}
}

func TestRegionRect(t *testing.T) {
	if r := (Region{}).Rect(1920, 1080); r != image.Rect(0, 0, 1920, 1080) {
		t.Errorf("whole: %v", r)
	}
	if r := (Region{X: 0.25, Y: 0.5, W: 0.5, H: 0.25}).Rect(1920, 1080); r != image.Rect(480, 540, 1440, 810) {
		t.Errorf("quarter: %v", r)
	}
	if r := (Region{X: 0.999, Y: 0.999, W: 0.0001, H: 0.0001}).Rect(100, 100); r.Dx() < 1 || r.Dy() < 1 || r.Max.X > 100 {
		t.Errorf("tiny: %v", r)
	}
	if (Region{X: 0.5, Y: 0, W: 0.6, H: 1}).Valid() == nil || (Region{X: 0.1, Y: 0.1, W: 0.5, H: 0.5}).Valid() != nil || (Region{}).Valid() != nil {
		t.Error("Valid")
	}
}
