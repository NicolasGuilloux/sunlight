// Package ready is the server side of the ready probes: reference images
// for image probes (saved from a capture of the display or an upload),
// their templates in launch plans, and a check of a configuration from the
// web UI. The probes themselves run in `sunlight launch` (session package).
package ready

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/draw"
	_ "image/jpeg" // uploads
	"image/png"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/display"
	"github.com/NicolasGuilloux/sunlight/internal/imgmatch"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// MaxReferenceSide bounds the stored reference images (they are reduced to
// imgmatch.MaxSide for matching; the stored copy is for the web UI).
const MaxReferenceSide = 640

// Store keeps the reference images in a directory (<data-dir>/ready).
type Store struct {
	Dir string
	Log *slog.Logger
}

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,120}\.png$`)

// Path resolves an image probe's image: a file name in the store, or an
// absolute path.
func (s *Store) Path(name string) (string, error) {
	if filepath.IsAbs(name) {
		return name, nil
	}
	if !nameRE.MatchString(name) {
		return "", fmt.Errorf("image %q: want a name saved by Sunlight (lowercase .png) or an absolute path", name)
	}
	return filepath.Join(s.Dir, name), nil
}

// Load decodes a reference image.
func (s *Store) Load(name string) (image.Image, error) {
	p, err := s.Path(name)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, _, err := image.Decode(io.LimitReader(f, 64<<20))
	if err != nil {
		return nil, fmt.Errorf("image %s: %w", name, err)
	}
	return img, nil
}

// Check verifies that every image probe of c has a readable reference.
func (s *Store) Check(c provider.ReadyConfig) error {
	var errs []error
	for i, p := range c.Probes {
		if p.Type != provider.ProbeImage {
			continue
		}
		if _, err := s.Load(p.Image); err != nil {
			errs = append(errs, fmt.Errorf("probes[%d]: %w", i, err))
		}
	}
	return errors.Join(errs...)
}

var slugRE = regexp.MustCompile(`[^a-z0-9]+`)

func slug(s string) string {
	s = strings.Trim(slugRE.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > 40 {
		s = s[:40]
	}
	if s == "" {
		s = "x"
	}
	return s
}

// Save stores a reference image for a game and returns its name.
func (s *Store) Save(providerID, gameID string, img image.Image) (string, error) {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return "", err
	}
	b := make([]byte, 4)
	rand.Read(b)
	name := fmt.Sprintf("%s-%s-%s.png", slug(providerID), slug(gameID), hex.EncodeToString(b))
	var buf bytes.Buffer
	if err := png.Encode(&buf, Shrink(img, MaxReferenceSide)); err != nil {
		return "", err
	}
	tmp := filepath.Join(s.Dir, name+".tmp")
	if err := os.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
		return "", err
	}
	return name, os.Rename(tmp, filepath.Join(s.Dir, name))
}

// Prepare fills the templates of the image probes of a launch plan. A
// reference that cannot be read leaves the probe without a template: the
// runner reports it as never matching, the launch goes on.
func (s *Store) Prepare(plan *provider.LaunchPlan) {
	for i := range plan.Ready.Probes {
		p := &plan.Ready.Probes[i]
		p.Template = nil
		if p.Type != provider.ProbeImage {
			continue
		}
		img, err := s.Load(p.Image)
		if err != nil {
			if s.Log != nil {
				s.Log.Warn("ready probe: reference image", "game", plan.Provider+"/"+plan.GameID, "err", err)
			}
			continue
		}
		t := imgmatch.Template(img)
		p.Template = &t
	}
}

// Shrink scales img down so that its longest side is at most side (box
// filter), keeping it as it is when it is small enough.
func Shrink(img image.Image, side int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= side && h <= side {
		return img
	}
	nw, nh := side, max(1, h*side/w)
	if h > w {
		nw, nh = max(1, w*side/h), side
	}
	out := image.NewRGBA(image.Rect(0, 0, nw, nh))
	src := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(src, src.Bounds(), img, b.Min, draw.Src)
	for y := 0; y < nh; y++ {
		y0, y1 := y*h/nh, max((y+1)*h/nh, y*h/nh+1)
		for x := 0; x < nw; x++ {
			x0, x1 := x*w/nw, max((x+1)*w/nw, x*w/nw+1)
			var r, g, bl, n uint32
			for sy := y0; sy < y1; sy++ {
				i := src.PixOffset(x0, sy)
				for sx := x0; sx < x1; sx++ {
					r += uint32(src.Pix[i])
					g += uint32(src.Pix[i+1])
					bl += uint32(src.Pix[i+2])
					i += 4
					n++
				}
			}
			o := out.PixOffset(x, y)
			out.Pix[o], out.Pix[o+1], out.Pix[o+2], out.Pix[o+3] = uint8(r/n), uint8(g/n), uint8(bl/n), 255
		}
	}
	return out
}

// Crop returns the region of img (fractions of its size).
func Crop(img image.Image, r imgmatch.Region) image.Image {
	b := img.Bounds()
	rect := r.Rect(b.Dx(), b.Dy()).Add(b.Min)
	out := image.NewRGBA(image.Rect(0, 0, rect.Dx(), rect.Dy()))
	draw.Draw(out, out.Bounds(), img, rect.Min, draw.Src)
	return out
}

// TestResult is what a check from the web UI found for one probe.
type TestResult struct {
	Type      string   `json:"type"`
	Matched   bool     `json:"matched"`
	Score     *float64 `json:"score,omitempty"`
	Threshold float64  `json:"threshold,omitempty"`
	// Note explains a probe that can only be checked during a launch.
	Note  string `json:"note,omitempty"`
	Error string `json:"error,omitempty"`
}

// Test checks a configuration once, now, from the server: image probes
// against the current display, log probes against the whole file, command
// probes by running them once. Window probes of the game's own windows
// need its processes, so they are only checked during a launch (title
// probes of any process are checked). disp may be nil (no display).
func (s *Store) Test(ctx context.Context, c provider.ReadyConfig, disp display.Display, dispErr error) []TestResult {
	c = c.Effective()
	out := make([]TestResult, 0, len(c.Probes))
	noDisplay := "no display to inspect from the server"
	if dispErr != nil {
		noDisplay = dispErr.Error()
	}
	for _, p := range c.Probes {
		r := TestResult{Type: p.Type}
		switch p.Type {
		case provider.ProbeFullscreen, provider.ProbeWindow:
			if p.Owner != "any" {
				r.Note = "checked during a launch: it needs the game's processes"
				break
			}
			if disp == nil {
				r.Error = noDisplay
				break
			}
			st, err := disp.Windows(display.Query{Title: regexp.MustCompile(p.Title), AnyOwner: true})
			if err != nil {
				r.Error = err.Error()
				break
			}
			r.Note = "windows titled like this: " + st.String()
			r.Matched = st == display.Fullscreen || (p.Type == provider.ProbeWindow && st == display.Shown)
		case provider.ProbeImage:
			r.Threshold = p.Threshold
			img, err := s.Load(p.Image)
			if err != nil {
				r.Error = err.Error()
				break
			}
			if disp == nil {
				r.Error = noDisplay
				break
			}
			region := imgmatch.Region{}
			if p.Region != nil {
				region = *p.Region
			}
			cur, err := disp.Capture(region)
			if err != nil {
				r.Error = err.Error()
				break
			}
			score := float64(int(imgmatch.Match(imgmatch.Template(img), cur)*1000+0.5)) / 1000
			r.Score, r.Matched = &score, score >= p.Threshold
		case provider.ProbeLog:
			r.Note = "the whole file is searched here; during a launch, only what the game writes after it starts"
			re, err := regexp.Compile(p.Pattern)
			if err != nil {
				r.Error = err.Error()
				break
			}
			found, err := searchFile(expandHome(p.Path), re)
			r.Matched = found
			if err != nil {
				r.Error = err.Error()
			}
		case provider.ProbeCommand:
			r.Note = "ran once on the server"
			r.Matched, r.Error = runOnce(ctx, p)
		}
		out = append(out, r)
	}
	return out
}

func searchFile(path string, re *regexp.Regexp) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return false, err
	}
	const tail = 4 << 20
	if fi.Size() > tail {
		f.Seek(fi.Size()-tail, io.SeekStart)
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return false, err
	}
	for _, l := range bytes.Split(b, []byte{'\n'}) {
		if re.Match(bytes.TrimRight(l, "\r")) {
			return true, nil
		}
	}
	return false, nil
}

func runOnce(ctx context.Context, p provider.ReadyProbe) (bool, string) {
	argv := provider.SplitArgs(p.Command)
	if p.Shell {
		if runtime.GOOS == "windows" {
			argv = []string{"cmd", "/C", p.Command}
		} else {
			argv = []string{"sh", "-c", p.Command}
		}
	}
	if len(argv) == 0 {
		return false, "empty command"
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).CombinedOutput()
	if err != nil {
		msg := err.Error()
		if o := strings.TrimSpace(string(out)); o != "" {
			if len(o) > 200 {
				o = o[:200]
			}
			msg += ": " + o
		}
		return false, msg
	}
	return true, ""
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}
