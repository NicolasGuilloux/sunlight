// Package catalog defines the store-agnostic model exposed by the API (games,
// downloads, libraries) and the Store interface each game store implements.
package catalog

import (
	"context"
	"errors"
	"time"
)

// State is the lifecycle state of a game on this machine.
type State string

const (
	StateNotInstalled   State = "not_installed"
	StateInstalled      State = "installed"
	StateRequested      State = "install_requested" // command sent, waiting for the store client to react
	StateQueued         State = "queued"
	StateDownloading    State = "downloading"
	StatePaused         State = "paused"
	StateUpdateRequired State = "update_required"
	StateUninstalling   State = "uninstalling"
)

// Active reports whether the state belongs in the downloads list.
func (s State) Active() bool {
	switch s {
	case StateRequested, StateQueued, StateDownloading, StatePaused, StateUninstalling:
		return true
	}
	return false
}

// Artwork holds public image URLs for a game.
type Artwork struct {
	Portrait string `json:"portrait,omitempty"` // 600x900 library capsule
	Hero     string `json:"hero,omitempty"`     // library background
	Logo     string `json:"logo,omitempty"`
	Header   string `json:"header,omitempty"` // 460x215 store header
}

// Progress describes a running download.
type Progress struct {
	BytesDownloaded int64   `json:"bytes_downloaded"`
	BytesTotal      int64   `json:"bytes_total"`
	BytesStaged     int64   `json:"bytes_staged,omitempty"`
	BytesToStage    int64   `json:"bytes_to_stage,omitempty"`
	Percent         float64 `json:"percent"`
	SpeedBps        float64 `json:"speed_bps"`             // bytes per second, smoothed
	ETASeconds      int64   `json:"eta_seconds,omitempty"` // 0 when unknown
}

// Game is one entry of the merged library.
type Game struct {
	Store           string     `json:"store"`
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	Installed       bool       `json:"installed"`
	Owned           bool       `json:"owned"`
	State           State      `json:"state"`
	SizeOnDisk      int64      `json:"size_on_disk,omitempty"`
	InstallDir      string     `json:"install_dir,omitempty"`
	Library         string     `json:"library,omitempty"`
	BuildID         string     `json:"build_id,omitempty"`
	LastPlayed      *time.Time `json:"last_played,omitempty"`
	LastUpdated     *time.Time `json:"last_updated,omitempty"`
	PlaytimeMinutes int64      `json:"playtime_minutes,omitempty"`
	Artwork         Artwork    `json:"artwork"`
	Progress        *Progress  `json:"progress,omitempty"`
}

// Download is an active or queued operation.
type Download struct {
	Store       string    `json:"store"`
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	State       State     `json:"state"`
	Progress    Progress  `json:"progress"`
	RequestedAt time.Time `json:"requested_at,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
	// Hint is a human-readable note, e.g. when the store client seems to wait
	// for a confirmation on the PC.
	Hint string `json:"hint,omitempty"`
}

// Library is a place where games are installed.
type Library struct {
	Store      string `json:"store"`
	Path       string `json:"path"`
	Label      string `json:"label,omitempty"`
	TotalBytes int64  `json:"total_bytes,omitempty"`
	FreeBytes  int64  `json:"free_bytes,omitempty"`
	Games      int    `json:"games"`
	Error      string `json:"error,omitempty"`
}

// Store is a game store backend (Steam today, GOG and Epic later).
type Store interface {
	Name() string
	Games(ctx context.Context, opts ListOptions) ([]Game, error)
	Game(ctx context.Context, id string) (Game, error)
	Install(ctx context.Context, id string) (Download, error)
	Uninstall(ctx context.Context, id string) error
	Downloads() []Download
	Libraries(ctx context.Context) ([]Library, error)
	// Status returns store-specific diagnostics for /v1/system.
	Status(ctx context.Context) any
}

// ListOptions tunes Games.
type ListOptions struct {
	Refresh bool // bypass caches (e.g. re-query the owned games API)
}

// Errors shared by stores, mapped to HTTP statuses by the API.
var (
	ErrNotFound         = errors.New("game not found")
	ErrInvalidID        = errors.New("invalid game id")
	ErrAlreadyInstalled = errors.New("game already installed")
	ErrNotInstalled     = errors.New("game not installed")
	ErrBusy             = errors.New("an operation is already running for this game")
	ErrUnavailable      = errors.New("store client unavailable")
)
