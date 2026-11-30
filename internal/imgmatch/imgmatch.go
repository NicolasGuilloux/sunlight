// Package imgmatch compares a region of the display with a reference image
// (the "image" ready probe). Both sides are reduced to small grayscale
// images and compared with a zero-mean normalized cross-correlation, which
// ignores brightness and contrast changes (HDR, gamma, stream scaling) and
// costs a few microseconds: the runner can check several times a second.
package imgmatch

import (
	"errors"
	"image"
	"image/color"
	"math"
)

// MaxSide is the largest side of a template: references are reduced to fit
// in MaxSide x MaxSide, keeping their aspect ratio.
const MaxSide = 64

// Region is a part of the display in fractions of its size (0..1), so a
// reference taken at one resolution matches at another. The zero Region is
// the whole display.
type Region struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// Whole reports whether r is the whole display.
func (r Region) Whole() bool { return r.W <= 0 || r.H <= 0 }

// Valid checks that r lies inside the display.
func (r Region) Valid() error {
	if r.Whole() && r.X == 0 && r.Y == 0 {
		return nil
	}
	if r.X < 0 || r.Y < 0 || r.W <= 0 || r.H <= 0 || r.X+r.W > 1.0001 || r.Y+r.H > 1.0001 {
		return errors.New("region: x, y, w, h are fractions of the display (0 to 1) and must stay inside it")
	}
	return nil
}

// Rect converts r to pixels of a w x h surface. The rectangle is at least
// one pixel and stays inside the surface.
func (r Region) Rect(w, h int) image.Rectangle {
	if r.Whole() {
		return image.Rect(0, 0, w, h)
	}
	x0 := clamp(int(math.Floor(r.X*float64(w))), 0, w-1)
	y0 := clamp(int(math.Floor(r.Y*float64(h))), 0, h-1)
	x1 := clamp(int(math.Ceil((r.X+r.W)*float64(w))), x0+1, w)
	y1 := clamp(int(math.Ceil((r.Y+r.H)*float64(h))), y0+1, h)
	return image.Rect(x0, y0, x1, y1)
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// Gray is a small 8-bit grayscale image. Pix is W*H bytes, row by row (it
// travels as base64 in JSON).
type Gray struct {
	W   int    `json:"w"`
	H   int    `json:"h"`
	Pix []byte `json:"pix"`
}

// Valid reports whether g holds an image.
func (g Gray) Valid() bool { return g.W > 0 && g.H > 0 && len(g.Pix) == g.W*g.H }

// TemplateSize is the size of the template of a w x h reference.
func TemplateSize(w, h int) (int, int) {
	if w <= 0 || h <= 0 {
		return 0, 0
	}
	if w <= MaxSide && h <= MaxSide {
		return w, h
	}
	if w >= h {
		return MaxSide, max(1, int(math.Round(float64(h)*MaxSide/float64(w))))
	}
	return max(1, int(math.Round(float64(w)*MaxSide/float64(h)))), MaxSide
}

// Template reduces a reference image to its template.
func Template(img image.Image) Gray {
	b := img.Bounds()
	w, h := TemplateSize(b.Dx(), b.Dy())
	return Reduce(img, b, w, h)
}

// Reduce averages the pixels of rect in img down to a w x h grayscale
// image (box filter: each output pixel is the mean of the pixels it
// covers, so thin text survives better than with point sampling).
func Reduce(img image.Image, rect image.Rectangle, w, h int) Gray {
	rect = rect.Intersect(img.Bounds())
	g := Gray{W: w, H: h, Pix: make([]byte, w*h)}
	if rect.Empty() || w <= 0 || h <= 0 {
		return Gray{}
	}
	sw, sh := rect.Dx(), rect.Dy()
	sums := make([]uint64, w*h)
	counts := make([]uint32, w*h)
	lum := luminance(img)
	for y := 0; y < sh; y++ {
		oy := y * h / sh
		for x := 0; x < sw; x++ {
			ox := x * w / sw
			i := oy*w + ox
			sums[i] += uint64(lum(rect.Min.X+x, rect.Min.Y+y))
			counts[i]++
		}
	}
	for i := range g.Pix {
		if counts[i] > 0 {
			g.Pix[i] = byte(sums[i] / uint64(counts[i]))
		}
	}
	// A target larger than the source leaves empty cells: fill them from
	// the nearest source pixel.
	for oy := 0; oy < h; oy++ {
		for ox := 0; ox < w; ox++ {
			if counts[oy*w+ox] == 0 {
				g.Pix[oy*w+ox] = byte(lum(rect.Min.X+ox*sw/w, rect.Min.Y+oy*sh/h))
			}
		}
	}
	return g
}

// luminance returns a fast pixel reader (Rec. 601 luma, 0..255).
func luminance(img image.Image) func(x, y int) uint32 {
	switch m := img.(type) {
	case *image.RGBA:
		return func(x, y int) uint32 {
			i := m.PixOffset(x, y)
			return (299*uint32(m.Pix[i]) + 587*uint32(m.Pix[i+1]) + 114*uint32(m.Pix[i+2])) / 1000
		}
	case *image.NRGBA:
		return func(x, y int) uint32 {
			i := m.PixOffset(x, y)
			return (299*uint32(m.Pix[i]) + 587*uint32(m.Pix[i+1]) + 114*uint32(m.Pix[i+2])) / 1000
		}
	case *image.Gray:
		return func(x, y int) uint32 { return uint32(m.Pix[m.PixOffset(x, y)]) }
	}
	return func(x, y int) uint32 {
		return uint32(color.GrayModel.Convert(img.At(x, y)).(color.Gray).Y)
	}
}

// flatStd is the standard deviation (in gray levels) under which an image
// counts as flat: correlation means nothing there.
const flatStd = 4.0

// Score compares two grayscale images of the same size: 1 is identical,
// 0 unrelated (or anti-correlated). Textured references are compared by
// zero-mean normalized cross-correlation; a flat reference (a black or
// single-color screen) by the mean absolute difference.
func Score(ref, cur Gray) float64 {
	if !ref.Valid() || !cur.Valid() || ref.W != cur.W || ref.H != cur.H {
		return 0
	}
	n := float64(len(ref.Pix))
	var ma, mb float64
	for i := range ref.Pix {
		ma += float64(ref.Pix[i])
		mb += float64(cur.Pix[i])
	}
	ma, mb = ma/n, mb/n
	var cov, va, vb, mad float64
	for i := range ref.Pix {
		a, b := float64(ref.Pix[i])-ma, float64(cur.Pix[i])-mb
		cov += a * b
		va += a * a
		vb += b * b
		mad += math.Abs(float64(ref.Pix[i]) - float64(cur.Pix[i]))
	}
	sa, sb := math.Sqrt(va/n), math.Sqrt(vb/n)
	if sa < flatStd {
		return math.Max(0, 1-mad/n/64) // 64 levels off on average: no match
	}
	if sb < flatStd {
		return 0 // textured reference, flat screen
	}
	return math.Max(0, cov/math.Sqrt(va*vb))
}

// Match reduces region of a captured image to the template's size and
// scores it.
func Match(tmpl Gray, img image.Image) float64 {
	if !tmpl.Valid() {
		return 0
	}
	return Score(tmpl, Reduce(img, img.Bounds(), tmpl.W, tmpl.H))
}
