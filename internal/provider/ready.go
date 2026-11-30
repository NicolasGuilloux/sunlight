package provider

import (
	"errors"
	"fmt"
	"regexp"

	"github.com/NicolasGuilloux/sunlight/internal/imgmatch"
)

// Ready probe types.
const (
	ProbeFullscreen = "fullscreen" // a window of the game covers the display
	ProbeWindow     = "window"     // a window of the game is visible
	ProbeImage      = "image"      // a region of the display looks like a reference image
	ProbeLog        = "log"        // a line of a file matches a pattern, from the launch on
	ProbeCommand    = "command"    // a command exits with status 0
)

// ProbeTypes lists the probe types, in the order the docs give them.
var ProbeTypes = []string{ProbeFullscreen, ProbeWindow, ProbeImage, ProbeLog, ProbeCommand}

// Defaults of ReadyConfig.
const (
	DefaultReadyDebounceMS = 750
	DefaultImageThreshold  = 0.9
	MaxReadyTimeoutSeconds = 3600
)

// ReadyConfig says how the runner knows that a game is on screen, so clients
// can keep a loading screen over the stream until then. It lives in
// provider definitions ("ready"), their game entries, and per game in
// overrides.json (any provider), and travels in the launch plan.
type ReadyConfig struct {
	// Immediate: ready as soon as the session runs (the desktop).
	Immediate bool `json:"immediate,omitempty"`
	// Match is "any" (default: the first probe that matches) or "all"
	// (every probe matches at the same time).
	Match string `json:"match,omitempty"`
	// Probes run together. None: one fullscreen probe.
	Probes []ReadyProbe `json:"probes,omitempty"`
	// TimeoutSeconds: detection gives up after this long (game.ready with
	// reason "timeout"). 0: the server's --ready-timeout.
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
	// DebounceMS: how long fullscreen, window and image probes must keep
	// matching (default 750; splash screens flash by).
	DebounceMS int `json:"debounce_ms,omitempty"`
}

// ReadyProbe is one detection. Which fields apply depends on Type.
type ReadyProbe struct {
	Type string `json:"type"`
	// Title (fullscreen, window) is a regular expression the window title
	// must match. Owner is "game" (default: windows of the game's
	// processes) or "any" (windows of any process, matched by Title only:
	// Steam Big Picture belongs to the Steam client).
	Title string `json:"title,omitempty"`
	Owner string `json:"owner,omitempty"`
	// Image (image) is the reference: a file name in <data-dir>/ready/ (the
	// web UI saves crops there) or an absolute path. Region is where to
	// look, in fractions of the display (default: all of it). Threshold is
	// the score to reach, 0 to 1 (default 0.9).
	Image     string           `json:"image,omitempty"`
	Region    *imgmatch.Region `json:"region,omitempty"`
	Threshold float64          `json:"threshold,omitempty"`
	// Path and Pattern (log): a regular expression searched in the lines
	// written to the file after the launch. "~/" is the home directory
	// where the game runs.
	Path    string `json:"path,omitempty"`
	Pattern string `json:"pattern,omitempty"`
	// Command (command) runs until it exits with 0, split into arguments
	// like provider commands, or with `sh -c` (`cmd /C`) when Shell is set.
	Command string `json:"command,omitempty"`
	Shell   bool   `json:"shell,omitempty"`
	// IntervalMS is the check period (defaults: 250 for windows and logs,
	// 400 for images, 1000 for commands).
	IntervalMS int `json:"interval_ms,omitempty"`
	// DelayMS waits this long after the probe matched before it counts
	// (default 0): for a sign that comes a bit before the picture, such as
	// a log line written before the game's own fade-in from black.
	DelayMS int `json:"delay_ms,omitempty"`
	// Template is the reduced reference image, filled by the server when it
	// builds a launch plan. Never set it by hand.
	Template *imgmatch.Gray `json:"template,omitempty"`
}

// Empty reports whether nothing is configured.
func (c ReadyConfig) Empty() bool {
	return !c.Immediate && c.Match == "" && len(c.Probes) == 0 && c.TimeoutSeconds == 0 && c.DebounceMS == 0
}

// Effective fills the defaults: a fullscreen probe when there is none,
// match "any", the debounce.
func (c ReadyConfig) Effective() ReadyConfig {
	if c.Match == "" {
		c.Match = "any"
	}
	if c.DebounceMS <= 0 {
		c.DebounceMS = DefaultReadyDebounceMS
	}
	if !c.Immediate && len(c.Probes) == 0 {
		c.Probes = []ReadyProbe{{Type: ProbeFullscreen}}
	}
	out := make([]ReadyProbe, len(c.Probes))
	for i, p := range c.Probes {
		if p.Type == ProbeImage && p.Threshold == 0 {
			p.Threshold = DefaultImageThreshold
		}
		if (p.Type == ProbeFullscreen || p.Type == ProbeWindow) && p.Owner == "" {
			p.Owner = "game"
		}
		out[i] = p
	}
	c.Probes = out
	return c
}

// Validate checks a configuration as a user wrote it.
func (c ReadyConfig) Validate() error {
	var errs []error
	switch c.Match {
	case "", "any", "all":
	default:
		errs = append(errs, fmt.Errorf("match: want any or all, not %q", c.Match))
	}
	if c.TimeoutSeconds < 0 || c.TimeoutSeconds > MaxReadyTimeoutSeconds {
		errs = append(errs, fmt.Errorf("timeout_seconds: 0 (server default) to %d", MaxReadyTimeoutSeconds))
	}
	if c.DebounceMS < 0 || c.DebounceMS > 60000 {
		errs = append(errs, errors.New("debounce_ms: 0 (default) to 60000"))
	}
	if c.Immediate && len(c.Probes) > 0 {
		errs = append(errs, errors.New("immediate takes no probes"))
	}
	if len(c.Probes) > 8 {
		errs = append(errs, errors.New("at most 8 probes"))
	}
	for i, p := range c.Probes {
		if err := p.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("probes[%d] (%s): %w", i, p.Type, err))
		}
	}
	return errors.Join(errs...)
}

// Validate checks one probe.
func (p ReadyProbe) Validate() error {
	re := func(field, v string) error {
		if v == "" {
			return nil
		}
		if _, err := regexp.Compile(v); err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
		return nil
	}
	if p.IntervalMS < 0 || p.IntervalMS > 60000 {
		return errors.New("interval_ms: 0 (default) to 60000")
	}
	if p.DelayMS < 0 || p.DelayMS > 60000 {
		return errors.New("delay_ms: 0 (default) to 60000")
	}
	if p.Template != nil {
		return errors.New("template is computed by the server: set image instead")
	}
	switch p.Type {
	case ProbeFullscreen, ProbeWindow:
		switch p.Owner {
		case "", "game":
		case "any":
			if p.Title == "" {
				return errors.New(`owner "any" needs a title`)
			}
		default:
			return fmt.Errorf("owner: want game or any, not %q", p.Owner)
		}
		return re("title", p.Title)
	case ProbeImage:
		if p.Image == "" {
			return errors.New("image: the reference image is required")
		}
		if p.Threshold < 0 || p.Threshold > 1 {
			return errors.New("threshold: 0 to 1")
		}
		if p.Region != nil {
			return p.Region.Valid()
		}
		return nil
	case ProbeLog:
		if p.Path == "" || p.Pattern == "" {
			return errors.New("path and pattern are required")
		}
		return re("pattern", p.Pattern)
	case ProbeCommand:
		if p.Command == "" {
			return errors.New("command is required")
		}
		return nil
	}
	return fmt.Errorf("type: want one of %v", ProbeTypes)
}
