package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/display"
	"github.com/NicolasGuilloux/sunlight/internal/imgmatch"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
	"github.com/NicolasGuilloux/sunlight/internal/ready"
	"github.com/NicolasGuilloux/sunlight/internal/session"
)

// Ready detection settings of a game (web UI, MCP): the provider's
// default, the user's override (overrides.json), reference images.

// grab is a captured or uploaded screen kept for the crop step.
type grab struct {
	img     image.Image
	expires time.Time
}

const (
	grabTTL     = 15 * time.Minute
	maxGrabs    = 4
	previewSide = 1280
)

func (s *Server) openDisplay() (display.Display, error) {
	if s.OpenDisplay != nil {
		return s.OpenDisplay()
	}
	return display.Open()
}

func (s *Server) readyTimeout() time.Duration {
	if s.ReadyTimeout > 0 {
		return s.ReadyTimeout
	}
	return session.DefaultReadyTimeout
}

// ReadyInfo is the answer of GET .../ready.
type ReadyInfo struct {
	Provider string `json:"provider"`
	ID       string `json:"id"`
	// Default is the provider's configuration (empty: the fullscreen
	// probe), Override the user's (nil when none), Effective what a launch
	// uses, with the defaults filled.
	Default   provider.ReadyConfig  `json:"default"`
	Override  *provider.ReadyConfig `json:"override"`
	Effective provider.ReadyConfig  `json:"effective"`
	// TimeoutSeconds is the deadline a launch uses.
	TimeoutSeconds int      `json:"timeout_seconds"`
	ProbeTypes     []string `json:"probe_types"`
}

// GameReady returns the ready settings of a game (web UI, MCP get_ready).
func (s *Server) GameReady(ctx context.Context, pid, id string) (ReadyInfo, error) {
	def, ov, err := s.Providers.ReadyConfig(ctx, pid, id)
	if err != nil {
		return ReadyInfo{}, err
	}
	use := def
	if ov != nil {
		use = *ov
	}
	timeout := int(s.readyTimeout() / time.Second)
	if use.TimeoutSeconds > 0 {
		timeout = use.TimeoutSeconds
	}
	return ReadyInfo{Provider: pid, ID: id, Default: def, Override: ov, Effective: use.Effective(),
		TimeoutSeconds: timeout, ProbeTypes: provider.ProbeTypes}, nil
}

func (s *Server) handleReadyGet(w http.ResponseWriter, r *http.Request) {
	info, err := s.GameReady(r.Context(), r.PathValue("provider"), r.PathValue("id"))
	if err != nil {
		s.providerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// SetGameReady validates and saves the ready override of a game (nil
// removes it), and returns the new settings (web UI, MCP set_ready).
func (s *Server) SetGameReady(ctx context.Context, pid, id string, c *provider.ReadyConfig) (ReadyInfo, error) {
	if s.Ready == nil || s.Overrides == nil {
		return ReadyInfo{}, fmt.Errorf("%w: ready settings are disabled on this server", provider.ErrNotSupported)
	}
	if _, _, err := s.Providers.ReadyConfig(ctx, pid, id); err != nil {
		return ReadyInfo{}, err
	}
	if c != nil {
		if err := c.Validate(); err != nil {
			return ReadyInfo{}, &badRequest{err}
		}
		if err := s.Ready.Check(*c); err != nil {
			return ReadyInfo{}, &badRequest{err}
		}
	}
	if err := s.Overrides.SetReady(pid, id, c); err != nil {
		return ReadyInfo{}, err
	}
	return s.GameReady(ctx, pid, id)
}

type badRequest struct{ error }

func (s *Server) handleReadyPut(w http.ResponseWriter, r *http.Request) {
	pid, id := r.PathValue("provider"), r.PathValue("id")
	var c *provider.ReadyConfig
	if err := decodeStrict(r, &c, 64<<10); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body: "+err.Error())
		return
	}
	s.saveReady(w, r, pid, id, c)
}

func (s *Server) handleReadyDelete(w http.ResponseWriter, r *http.Request) {
	s.saveReady(w, r, r.PathValue("provider"), r.PathValue("id"), nil)
}

func (s *Server) saveReady(w http.ResponseWriter, r *http.Request, pid, id string, c *provider.ReadyConfig) {
	if _, err := s.SetGameReady(r.Context(), pid, id, c); err != nil {
		var bad *badRequest
		if errors.As(err, &bad) {
			writeError(w, http.StatusBadRequest, "invalid_ready", bad.Error())
			return
		}
		s.providerError(w, err)
		return
	}
	s.Log.Info("game ready detection changed", "provider", pid, "id", id, "by", clientName(r), "reset", c == nil)
	s.handleReadyGet(w, r)
}

// handleReadyTest checks a configuration now (the body, else the saved
// one) against the PC's display, files and commands.
func (s *Server) handleReadyTest(w http.ResponseWriter, r *http.Request) {
	pid, id := r.PathValue("provider"), r.PathValue("id")
	info, err := s.GameReady(r.Context(), pid, id)
	if err != nil {
		s.providerError(w, err)
		return
	}
	c := info.Effective
	body, _ := io.ReadAll(http.MaxBytesReader(nil, r.Body, 64<<10))
	if len(bytes.TrimSpace(body)) > 0 && string(bytes.TrimSpace(body)) != "null" {
		var in provider.ReadyConfig
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body: "+err.Error())
			return
		}
		if err := in.Validate(); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_ready", err.Error())
			return
		}
		c = in
	}
	d, dispErr := s.openDisplay()
	if d != nil {
		defer d.Close()
	}
	res := map[string]any{"probes": s.Ready.Test(r.Context(), c, d, dispErr), "display": dispErr == nil}
	if dispErr != nil {
		res["display_error"] = dispErr.Error()
	}
	writeJSON(w, http.StatusOK, res)
}

// handleReadyGrab captures the PC's display for the crop step.
func (s *Server) handleReadyGrab(w http.ResponseWriter, r *http.Request) {
	d, err := s.openDisplay()
	if err != nil {
		writeError(w, http.StatusConflict, "no_display", "the server cannot see the PC's display: "+err.Error()+". Upload a screenshot instead.")
		return
	}
	defer d.Close()
	img, err := d.Capture(imgmatch.Region{})
	if err != nil {
		writeError(w, http.StatusConflict, "no_display", "capture failed: "+err.Error()+". Upload a screenshot instead.")
		return
	}
	s.answerGrab(w, img)
}

// handleReadyUpload takes a screenshot (PNG or JPEG body) for the crop step.
func (s *Server) handleReadyUpload(w http.ResponseWriter, r *http.Request) {
	img, _, err := image.Decode(http.MaxBytesReader(nil, r.Body, 32<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_image", "want a PNG or JPEG image: "+err.Error())
		return
	}
	s.answerGrab(w, img)
}

func (s *Server) answerGrab(w http.ResponseWriter, img image.Image) {
	b := make([]byte, 8)
	rand.Read(b)
	gid := hex.EncodeToString(b)
	now := time.Now()
	s.grabsMu.Lock()
	if s.grabs == nil {
		s.grabs = map[string]grab{}
	}
	for k, g := range s.grabs {
		if now.After(g.expires) {
			delete(s.grabs, k)
		}
	}
	for len(s.grabs) >= maxGrabs { // drop the oldest
		var oldest string
		for k, g := range s.grabs {
			if oldest == "" || g.expires.Before(s.grabs[oldest].expires) {
				oldest = k
			}
		}
		delete(s.grabs, oldest)
	}
	s.grabs[gid] = grab{img: img, expires: now.Add(grabTTL)}
	s.grabsMu.Unlock()
	bounds := img.Bounds()
	writeJSON(w, http.StatusOK, map[string]any{"grab_id": gid, "width": bounds.Dx(), "height": bounds.Dy(),
		"image": dataURL(ready.Shrink(img, previewSide))})
}

func dataURL(img image.Image) string {
	var buf bytes.Buffer
	png.Encode(&buf, img)
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

// handleReadyReference saves a region of a grab as a reference image of
// the game: {"grab_id", "region"} -> {"image", "region", "preview"}.
func (s *Server) handleReadyReference(w http.ResponseWriter, r *http.Request) {
	pid, id := r.PathValue("provider"), r.PathValue("id")
	if _, _, err := s.Providers.ReadyConfig(r.Context(), pid, id); err != nil {
		s.providerError(w, err)
		return
	}
	var in struct {
		GrabID string          `json:"grab_id"`
		Region imgmatch.Region `json:"region"`
	}
	if err := decodeStrict(r, &in, 4<<10); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body: "+err.Error())
		return
	}
	if err := in.Region.Valid(); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	s.grabsMu.Lock()
	g, ok := s.grabs[in.GrabID]
	s.grabsMu.Unlock()
	if !ok || time.Now().After(g.expires) {
		writeError(w, http.StatusNotFound, "grab_not_found", "the capture expired: grab the display again")
		return
	}
	crop := ready.Crop(g.img, in.Region)
	name, err := s.Ready.Save(pid, id, crop)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.Log.Info("ready reference image saved", "provider", pid, "id", id, "image", name, "by", clientName(r))
	writeJSON(w, http.StatusOK, map[string]any{"image": name, "region": in.Region, "preview": dataURL(ready.Shrink(crop, 320))})
}

// handleReadyImage serves a stored reference image.
func (s *Server) handleReadyImage(w http.ResponseWriter, r *http.Request) {
	path, err := s.Ready.Path(r.PathValue("name")) // a name: never an absolute path here
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "no such image")
		return
	}
	b, err := os.ReadFile(path)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "no such image")
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Write(b)
}
