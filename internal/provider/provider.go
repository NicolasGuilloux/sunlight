// Package provider defines the model exposed by the API (games, downloads,
// libraries, launch plans) and the Provider interface implemented by each
// source of games: Steam today, emulators and other stores later.
//
// A provider must list games. Everything else is optional and declared by
// implementing one of the capability interfaces below (Launcher, Installer,
// MetadataSource). The Registry combines the providers, adds shared artwork
// (SteamGridDB) and exposes what each one supports.
package provider

import (
	"context"
	"errors"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/i18n"
)

// Provider is a source of games.
type Provider interface {
	// ID is the short identifier used in URLs ("/v1/games/steam/570").
	// Lowercase letters, digits and dashes.
	ID() string
	// Name is the display name ("Steam").
	Name() string
	Games(ctx context.Context, opts ListOptions) ([]Game, error)
	Game(ctx context.Context, id string) (Game, error)
	// Status returns provider-specific diagnostics for /v1/system.
	Status(ctx context.Context) any
}

// Launcher is implemented by providers that can start a game.
//
// The provider does not start the game itself: it describes how to start it
// (LaunchPlan), and the plan runs wherever Sunshine runs `sunlight launch`,
// next to the display the stream captures. That is a different container from
// the Sunlight server in the steam-headless sidecar setup, hence the plan.
type Launcher interface {
	// LaunchPlan returns how to start game id fullscreen. env holds what
	// Sunshine passed to the launch command (client resolution, fps, HDR...)
	// so the provider can adapt the command line. Errors: ErrNotFound,
	// ErrNotInstalled, ErrInvalidID.
	LaunchPlan(ctx context.Context, id string, env SunshineEnv) (LaunchPlan, error)
}

// Installer is implemented by providers that can install games.
type Installer interface {
	Install(ctx context.Context, id string) (Download, error)
	Uninstall(ctx context.Context, id string) error
	Downloads() []Download
	Libraries(ctx context.Context) ([]Library, error)
}

// Canceller is implemented by installers that can cancel an install that is
// requested, queued, downloading or paused. Cancel returns the download as it
// is after the cancel (state not_installed when the request was simply
// dropped, uninstalling while the store client removes a partial download).
// Errors: ErrNotDownloading when nothing is pending or active for the game.
type Canceller interface {
	Cancel(ctx context.Context, id string) (Download, error)
}

// Pauser is implemented by installers that can pause and resume a download.
type Pauser interface {
	Pause(ctx context.Context, id string) (Download, error)
	Resume(ctx context.Context, id string) (Download, error)
}

// Updater is implemented by installers that can start the update of a game
// in state update_required.
type Updater interface {
	Update(ctx context.Context, id string) (Download, error)
}

// LibraryInstaller is implemented by installers that can install a game into
// a chosen library (a Library.Path). A provider whose mechanism depends on
// its configuration also implements InstallLibraryEnabled; install_library
// is false while it returns false.
type LibraryInstaller interface {
	InstallTo(ctx context.Context, id, library string) (Download, error)
}

// MetadataSource is implemented by providers that know more about a game
// than its name: description, genres, developers, screenshots...
type MetadataSource interface {
	// Details returns the metadata in lang (ISO 639-1, e.g. "fr"), falling
	// back to English when the source has no translation.
	Details(ctx context.Context, id, lang string) (Details, error)
}

// Runner is implemented by providers with a background job (download
// tracking, file watching). Run blocks until ctx is cancelled.
type Runner interface {
	Run(ctx context.Context)
}

// Capabilities says what a provider supports. Derived from the interfaces it
// implements; see CapabilitiesOf.
type Capabilities struct {
	Launch   bool `json:"launch"`
	Stop     bool `json:"stop"`
	Install  bool `json:"install"`
	Metadata bool `json:"metadata"`
	Artwork  bool `json:"artwork"`
	// Edit: games can be added, changed and removed (custom providers).
	Edit bool `json:"edit"`
	// Download control (Canceller, Pauser, Updater, LibraryInstaller).
	// Pause covers both pause and resume.
	Cancel         bool `json:"cancel"`
	Pause          bool `json:"pause"`
	Update         bool `json:"update"`
	InstallLibrary bool `json:"install_library"`
}

// CapabilitiesOf inspects p. Stopping is part of launching: the runner that
// started a game knows how to stop it.
func CapabilitiesOf(p Provider) Capabilities {
	_, launch := p.(Launcher)
	_, install := p.(Installer)
	_, meta := p.(MetadataSource)
	ed, edit := p.(interface{ Editable() bool })
	_, cancel := p.(Canceller)
	_, pause := p.(Pauser)
	_, update := p.(Updater)
	_, lib := p.(LibraryInstaller)
	if le, ok := p.(interface{ InstallLibraryEnabled() bool }); ok && !le.InstallLibraryEnabled() {
		lib = false
	}
	return Capabilities{Launch: launch, Stop: launch, Install: install, Metadata: meta, Edit: edit && ed.Editable(),
		Cancel: install && cancel, Pause: install && pause, Update: install && update, InstallLibrary: install && lib}
}

// ListOptions tunes Games.
type ListOptions struct {
	Refresh bool // bypass caches (e.g. re-query the owned games API)
}

// ---------------------------------------------------------------------------
// Games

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

// Artwork holds the images of a game: public URLs, or absolute paths of
// local files, which the API serves under
// /v1/games/{provider}/{id}/artwork/{kind}.
type Artwork struct {
	Portrait string `json:"portrait,omitempty"` // 600x900 library capsule
	// PortraitClean is a 600x900 cover without the game's logo or title
	// (SteamGridDB "no_logo" grids only: other sources bake the logo in).
	PortraitClean string `json:"portrait_clean,omitempty"`
	Hero          string `json:"hero,omitempty"`   // wide library background
	Logo          string `json:"logo,omitempty"`   // transparent logo
	Header        string `json:"header,omitempty"` // 460x215 store header
	Icon          string `json:"icon,omitempty"`   // square icon
}

// Merge returns a with its empty fields taken from fallback.
func (a Artwork) Merge(fallback Artwork) Artwork {
	pick := func(x, y string) string {
		if x != "" {
			return x
		}
		return y
	}
	return Artwork{
		Portrait:      pick(a.Portrait, fallback.Portrait),
		PortraitClean: pick(a.PortraitClean, fallback.PortraitClean),
		Hero:          pick(a.Hero, fallback.Hero),
		Logo:          pick(a.Logo, fallback.Logo),
		Header:        pick(a.Header, fallback.Header),
		Icon:          pick(a.Icon, fallback.Icon),
	}
}

// Empty reports whether no image is set.
func (a Artwork) Empty() bool { return a == Artwork{} }

// ArtworkKinds are the artwork fields, in display order.
var ArtworkKinds = []string{"portrait", "portrait_clean", "hero", "logo", "header", "icon"}

// Get returns the image of a kind ("portrait", "hero"...).
func (a Artwork) Get(kind string) string {
	if p := a.field(kind); p != nil {
		return *p
	}
	return ""
}

// Set changes the image of a kind; unknown kinds are ignored.
func (a *Artwork) Set(kind, v string) {
	if p := a.field(kind); p != nil {
		*p = v
	}
}

func (a *Artwork) field(kind string) *string {
	switch kind {
	case "portrait":
		return &a.Portrait
	case "portrait_clean":
		return &a.PortraitClean
	case "hero":
		return &a.Hero
	case "logo":
		return &a.Logo
	case "header":
		return &a.Header
	case "icon":
		return &a.Icon
	}
	return nil
}

// ArtworkCandidate is an image a source offers for a game, to choose from.
type ArtworkCandidate struct {
	Kind   string `json:"kind"`            // an ArtworkKinds value
	URL    string `json:"url"`             // the image
	Thumb  string `json:"thumb,omitempty"` // a smaller copy for previews
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
	Source string `json:"source"`          // "steamgriddb", "igdb", "provider"
	Style  string `json:"style,omitempty"` // the source's own label (SteamGridDB style, IGDB image type)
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
// Kinds of Game.
const (
	KindGame = "game"
	// KindShortcut is something to launch that is not a game (the desktop,
	// Steam Big Picture): left out of game lists and play statistics.
	KindShortcut = "shortcut"
)

type Game struct {
	Provider string `json:"provider"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	// Kind is KindGame or KindShortcut (set by the registry; clients treat a
	// missing kind as a game).
	Kind       string `json:"kind,omitempty"`
	Installed  bool   `json:"installed"`
	Owned      bool   `json:"owned"`
	State      State  `json:"state"`
	Running    bool   `json:"running,omitempty"`
	SizeOnDisk int64  `json:"size_on_disk,omitempty"`
	InstallDir string `json:"install_dir,omitempty"`
	Library    string `json:"library,omitempty"`
	// LibraryLabel names Library for people ("Switch", a Steam library's
	// label, else its path).
	LibraryLabel string `json:"library_label,omitempty"`
	// InstallSize estimates the disk space an install needs (bytes), for a
	// game that is not installed, when the provider knows it (Steam: the
	// depots for this OS in the client's app cache).
	InstallSize     int64      `json:"install_size,omitempty"`
	BuildID         string     `json:"build_id,omitempty"`
	LastPlayed      *time.Time `json:"last_played,omitempty"`
	LastUpdated     *time.Time `json:"last_updated,omitempty"`
	PlaytimeMinutes int64      `json:"playtime_minutes,omitempty"`
	Artwork         Artwork    `json:"artwork"`
	Progress        *Progress  `json:"progress,omitempty"`
	// SteamAppID links any game to its Steam app (Steam games, but also an
	// emulated port that exists on Steam). It gives SteamGridDB an exact
	// match; without it, artwork is looked up by name.
	SteamAppID uint32 `json:"steam_appid,omitempty"`
	// IGDBID pins the IGDB game used for metadata (otherwise searched by
	// name).
	IGDBID uint64 `json:"igdb_id,omitempty"`
	// SteamGridDBID pins the SteamGridDB game used for artwork (otherwise
	// found by Steam app id, then by name).
	SteamGridDBID int `json:"steamgriddb_id,omitempty"`
	// Platform is the system the game runs on for emulators ("snes", "ps2").
	Platform string `json:"platform,omitempty"`
	// PlatformName is Platform for people ("Nintendo Switch"), set by the
	// registry.
	PlatformName string `json:"platform_name,omitempty"`
	// Categories say what kind of game it is, for grouping a library:
	// genres such as "Action" or "RPG". Tags are finer labels: features
	// ("Single-player", "Full controller support") and the user's own
	// groups ("Favorites", a Steam collection). Both are provided by the
	// provider, in its default language, and may fill in over time (see
	// events.MetadataUpdated).
	Categories []string `json:"categories,omitempty"`
	Tags       []string `json:"tags,omitempty"`
	// Editable: the game was added by hand (custom provider) and can be
	// changed or removed.
	Editable bool `json:"editable,omitempty"`
	// Activity is the play history Sunlight recorded for the game (sessions
	// started through `sunlight launch`), nil when it was never played that
	// way. LastPlayed and PlaytimeMinutes above also take it into account.
	Activity *Activity `json:"activity,omitempty"`
	// Favorite and Hidden are the user's marks kept by Sunlight (shared by
	// every client of this PC); see Registry.Flags.
	Favorite bool `json:"favorite,omitempty"`
	Hidden   bool `json:"hidden,omitempty"`
	// Details is filled by GET /v1/games/{provider}/{id} only.
	Details *Details `json:"details,omitempty"`
}

// Activity sums up the sessions of a game recorded by Sunlight. Sessions
// shorter than a minimum (a launch that failed) are not counted.
type Activity struct {
	LastPlayed         time.Time `json:"last_played"`          // end of the last session
	LastSessionSeconds int64     `json:"last_session_seconds"` // its duration
	TotalSeconds       int64     `json:"total_seconds"`
	Sessions           int       `json:"sessions"`
}

// Details is the descriptive metadata of a game.
type Details struct {
	ShortDescription string   `json:"short_description,omitempty"`
	Description      string   `json:"description,omitempty"`      // plain text
	DescriptionHTML  string   `json:"description_html,omitempty"` // as provided by the source
	Developers       []string `json:"developers,omitempty"`
	Publishers       []string `json:"publishers,omitempty"`
	Genres           []string `json:"genres,omitempty"`
	Features         []string `json:"features,omitempty"`     // "Single-player", "Full controller support"...
	ReleaseDate      string   `json:"release_date,omitempty"` // as displayed by the source
	// ReleaseDateISO is ReleaseDate as "YYYY-MM-DD", or "YYYY-MM" / "YYYY"
	// when only that is known; ReleaseYear its year. Both are omitted when
	// the date cannot be read (see ParseReleaseDate).
	ReleaseDateISO    string    `json:"release_date_iso,omitempty"`
	ReleaseYear       int       `json:"release_year,omitempty"`
	ComingSoon        bool      `json:"coming_soon,omitempty"`
	Website           string    `json:"website,omitempty"`
	RequiredAge       int       `json:"required_age,omitempty"`
	ControllerSupport string    `json:"controller_support,omitempty"` // "full", "partial"
	Platforms         []string  `json:"platforms,omitempty"`          // "windows", "linux", "mac"
	Metacritic        *Score    `json:"metacritic,omitempty"`
	Rating            int       `json:"rating,omitempty"` // 0-100, from the metadata source (IGDB)
	Languages         string    `json:"languages,omitempty"`
	Screenshots       []Media   `json:"screenshots,omitempty"`
	Movies            []Movie   `json:"movies,omitempty"`
	Source            string    `json:"source"`        // "steam-store", "igdb", "custom", joined with "+" when merged
	URL               string    `json:"url,omitempty"` // page of the game at the source
	Language          string    `json:"language"`
	FetchedAt         time.Time `json:"fetched_at"`
}

// Score is a review score.
type Score struct {
	Score int    `json:"score"`
	URL   string `json:"url,omitempty"`
}

// Media is an image with its thumbnail.
type Media struct {
	Thumbnail string `json:"thumbnail,omitempty"`
	Full      string `json:"full"`
}

// Movie is a trailer.
type Movie struct {
	Name      string `json:"name,omitempty"`
	Thumbnail string `json:"thumbnail,omitempty"`
	MP4       string `json:"mp4,omitempty"`
	WebM      string `json:"webm,omitempty"`
	HLS       string `json:"hls,omitempty"`
	YouTube   string `json:"youtube,omitempty"` // video id, when the source only has YouTube
}

// Download is an active or queued operation.
type Download struct {
	Provider    string    `json:"provider"`
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	State       State     `json:"state"`
	Progress    Progress  `json:"progress"`
	RequestedAt time.Time `json:"requested_at,omitzero"`
	UpdatedAt   time.Time `json:"updated_at"`
	// Hint is a human-readable note, e.g. when the store client seems to wait
	// for a confirmation on the PC. Set with SetHint: the API sends it in the
	// client's language (Localized); HintCode is its message key, the same in
	// every language.
	Hint     string     `json:"hint,omitempty"`
	HintCode string     `json:"hint_code,omitempty"`
	HintText *i18n.Text `json:"-"`
	// PromptID is the open prompt the install waits for (state
	// install_requested), e.g. which library to install into.
	PromptID string `json:"prompt_id,omitempty"`
	// Dependency marks a download the store client makes for another game
	// (Steam runtimes, for example), part of the same install: clients show
	// it under DependencyOf (the game's id, when known) or hide it, rather
	// than as a game of its own.
	Dependency   bool   `json:"dependency,omitempty"`
	DependencyOf string `json:"dependency_of,omitempty"`
}

// SetHint sets the hint (Hint in English until Localized; an empty text
// clears it).
func (d *Download) SetHint(t i18n.Text) {
	d.HintText = t.Ptr()
	d.Hint = t.String(i18n.English)
	d.HintCode = t.Key
}

// Localized returns d with its hint in lang.
func (d Download) Localized(lang string) Download {
	if d.HintText != nil {
		d.Hint = d.HintText.String(lang)
	}
	return d
}

// LocalizedDownloads localizes each download (a new slice).
func LocalizedDownloads(dl []Download, lang string) []Download {
	out := make([]Download, len(dl))
	for i, d := range dl {
		out[i] = d.Localized(lang)
	}
	return out
}

// Library is a place where games are installed.
type Library struct {
	Provider   string `json:"provider"`
	Path       string `json:"path"`
	Label      string `json:"label,omitempty"`
	TotalBytes int64  `json:"total_bytes,omitempty"`
	FreeBytes  int64  `json:"free_bytes,omitempty"`
	// UsedBytes is the size of the games installed in this library (not
	// the whole disk); DiskID groups libraries on the same disk, whose
	// total and free bytes are then the same.
	UsedBytes int64  `json:"used_bytes,omitempty"`
	DiskID    string `json:"disk_id,omitempty"`
	Games     int    `json:"games"`
	Error     string `json:"error,omitempty"`
}

// Errors shared by providers, mapped to HTTP statuses by the API.
var (
	ErrNotFound         = errors.New("game not found")
	ErrInvalidID        = errors.New("invalid game id")
	ErrAlreadyInstalled = errors.New("game already installed")
	ErrNotInstalled     = errors.New("game not installed")
	ErrBusy             = errors.New("an operation is already running for this game")
	ErrUnavailable      = errors.New("provider client unavailable")
	ErrNotSupported     = errors.New("not supported by this provider")
	ErrNotRunning       = errors.New("game not running")
	ErrNotDownloading   = errors.New("nothing to cancel: the game is not being installed")
	ErrUnknownLibrary   = errors.New("unknown library")
)
