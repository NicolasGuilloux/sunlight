package steam

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/i18n"
	"github.com/NicolasGuilloux/sunlight/internal/prompt"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
	"github.com/NicolasGuilloux/sunlight/internal/sysinfo"
)

// ProviderID is the provider identifier used in the API ("/v1/games/steam/570").
const ProviderID = "steam"

// Config configures the Steam store.
type Config struct {
	Root       string // Steam root; detected when empty
	PathMap    PathMapper
	WebAPIKey  string // optional, enables the complete owned games list
	SteamID64  string // optional, defaults to the most recent login
	Launcher   Launcher
	Events     *events.Broker
	Log        *slog.Logger
	OwnedTTL   time.Duration // cache duration of the owned list, default 15 min
	HTTPClient *http.Client
	// CDNBase is the artwork CDN, default https://cdn.cloudflare.steamstatic.com/steam/apps
	CDNBase string

	// ClientCmd is the Steam client command written in launch plans. The
	// plan runs next to Sunshine, so this is the command as seen there.
	// Default "steam" (Linux) or the registry SteamExe (Windows).
	ClientCmd string
	// LaunchArgs is an optional argument template added to every game
	// launch (`steam -applaunch <appid> <args>`), with the placeholders of
	// provider.ExpandArgs, e.g. "-fullscreen -w {width} -h {height}".
	LaunchArgs string
	// ResolutionEngines: the games of these engines (DetectEngine) get the
	// stream resolution in their launch arguments (Unity: -screen-width W
	// -screen-height H, Unreal: -ResX=W -ResY=H, Source: -w W -h H, Godot:
	// --resolution WxH), after LaunchArgs unless they set the size
	// themselves.
	ResolutionEngines []Engine
	// Gamescope, when set, is the command (template of provider.ExpandArgs)
	// that games launched during a stream run inside, e.g. "gamescope -W
	// {width} -H {height} -f": LaunchPlan.Wrapper. The client must run its
	// launch commands through `sunlight steam-launch-shell`
	// (STEAM_GAME_LAUNCH_SHELL).
	Gamescope string
	// StartTimeout is how long a launch waits for the game processes.
	StartTimeout time.Duration
	// AckTimeout is how long a launch waits for the running client to log
	// the command (console_log.txt) before it fails with "Steam did not
	// start the game" (default 25 s; negative disables). Only when the
	// client already ran for a while: a client starting up is slower.
	AckTimeout time.Duration
	// StoreAPIBase is the Steam store API, default https://store.steampowered.com/api
	StoreAPIBase string
	// Cache stores metadata responses; nil disables caching.
	Cache Cache
	// DetailsTTL is how long store metadata is cached, default 7 days.
	DetailsTTL time.Duration
	// Language of the categories and tags in game lists (ISO 639-1),
	// default "en".
	Language string
	// BackgroundDetails is the pause between two background store
	// requests filling categories and tags (default 1.5 s); negative
	// disables the background fetch.
	BackgroundDetails time.Duration
	// LibraryInstall is how an install goes into a chosen library:
	// LibraryInstallOff ("", default) or LibraryInstallManifest. With
	// manifest, an install with several libraries asks which one through
	// the prompter (provider.PromptUser).
	LibraryInstall string
	// RestartCmd restarts the Steam client in the manifest mode (shell
	// command). Default: `<ClientCmd> -shutdown`, wait for the client to
	// come back (restarted by a supervisor), else `<ClientCmd> -silent`.
	RestartCmd string
	// Busy says why the client must not restart now (empty when it may), e.g.
	// a game session or a stream. Running Steam games are always checked.
	Busy func() i18n.Text
	// RestartDelay gathers installs before the restart (default 5 s),
	// RestartPoll is the recheck period while busy (default 30 s) and
	// ClientBackTimeout how long the client may take to exit, then to come
	// back (default 90 s each).
	RestartDelay      time.Duration
	RestartPoll       time.Duration
	ClientBackTimeout time.Duration
	// Uninstall is how an uninstall, and the cancel of a download, happen:
	// UninstallDialog (steam://uninstall: Steam asks on the PC),
	// UninstallRestart (the files are removed while the client restarts,
	// no dialog) or UninstallAuto ("", default: restart with
	// LibraryInstallManifest and no RestartCmd, else dialog).
	Uninstall string
}

// Provider implements provider.Provider for Steam: listing, install,
// launch plans and metadata from the Steam store.
type Provider struct {
	cfg     Config
	tracker *Tracker
	owned   OwnedSource
	local   *LocalOwned
	log     *slog.Logger

	mu         sync.Mutex
	ownedCache []OwnedGame
	ownedAt    time.Time
	ownedErr   error
	ownedKind  string

	tagOnce sync.Once
	tags    *tagState

	imu      sync.Mutex // serializes install requests
	pmu      sync.Mutex
	prompter prompt.Prompter
	tickets  map[uint32]*prompt.Ticket // open library prompts by app

	rmu            sync.Mutex
	restartPending bool
	restartAgain   bool
	restart        func(ctx context.Context, down func()) error // restartClient; tests replace it
	gameRunning    func(root string) uint32                     // runningGame; tests replace it
}

// New creates the provider. The Steam root must exist.
func New(cfg Config) (*Provider, error) {
	root, err := FindRoot(cfg.Root)
	if err != nil {
		return nil, err
	}
	cfg.Root = root
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.OwnedTTL == 0 {
		cfg.OwnedTTL = 15 * time.Minute
	}
	if cfg.CDNBase == "" {
		cfg.CDNBase = "https://cdn.cloudflare.steamstatic.com/steam/apps"
	}
	if cfg.StoreAPIBase == "" {
		cfg.StoreAPIBase = "https://store.steampowered.com/api"
	}
	if cfg.DetailsTTL == 0 {
		cfg.DetailsTTL = 7 * 24 * time.Hour
	}
	if cfg.StartTimeout == 0 {
		cfg.StartTimeout = 3 * time.Minute
	}
	if cfg.AckTimeout == 0 {
		cfg.AckTimeout = defaultAckTimeout
	}
	if cfg.Language == "" {
		cfg.Language = "en"
	}
	if cfg.ClientCmd == "" {
		cfg.ClientCmd = defaultClientCmd(root)
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 15 * time.Second}
	}
	if cfg.Launcher == nil {
		return nil, errors.New("steam: a launcher is required")
	}
	if err := ValidLibraryInstall(cfg.LibraryInstall); err != nil {
		return nil, err
	}
	if err := ValidUninstall(cfg.Uninstall); err != nil {
		return nil, err
	}
	if cfg.Uninstall == UninstallRestart && cfg.RestartCmd != "" {
		return nil, errors.New("steam uninstall restart: Sunlight removes the files while it restarts the client itself; it cannot with a restart command")
	}
	s := &Provider{cfg: cfg, log: cfg.Log}
	s.restart, s.gameRunning = s.restartClient, runningGame
	s.tracker = &Tracker{Root: root, PathMap: cfg.PathMap, Events: cfg.Events, Log: cfg.Log}
	s.local = &LocalOwned{Root: root, SteamID64: cfg.SteamID64, Installed: s.tracker.Manifests}
	s.owned = s.local
	if cfg.WebAPIKey != "" {
		steamID := cfg.SteamID64
		if steamID == "" {
			if u, err := CurrentUser(root, ""); err == nil {
				steamID = u.SteamID64
			}
		}
		if steamID == "" {
			cfg.Log.Warn("steam web api key set but no SteamID64 configured or found in loginusers.vdf; using local files")
		} else {
			s.owned = &WebAPI{Key: cfg.WebAPIKey, SteamID: steamID, Client: cfg.HTTPClient}
		}
	}
	return s, nil
}

// Tracker exposes the download tracker (tests, diagnostics).
func (s *Provider) Tracker() *Tracker { return s.tracker }

// Root returns the Steam root in use.
func (s *Provider) Root() string { return s.cfg.Root }

// Run polls the libraries and fetches missing store details until ctx is
// cancelled.
func (s *Provider) Run(ctx context.Context) {
	if s.cfg.Cache != nil && s.cfg.BackgroundDetails >= 0 {
		go s.runDetailsQueue(ctx)
	}
	s.tracker.Run(ctx)
}

func (s *Provider) ID() string   { return ProviderID }
func (s *Provider) Name() string { return "Steam" }

// ClientCmd is the Steam client command written in launch plans ("steam",
// steam.exe on Windows).
func (s *Provider) ClientCmd() string { return s.cfg.ClientCmd }

// HasArtwork: Steam games come with Steam CDN artwork.
func (s *Provider) HasArtwork() bool { return true }

func (s *Provider) ensureScanned() {
	if !s.tracker.Scanned() {
		if err := s.tracker.Scan(); err != nil {
			s.log.Warn("steam scan", "err", err)
		}
	}
}

// ownedGames returns the cached owned list, refreshing it when stale. A Web
// API failure falls back to the local files so the library never goes empty.
func (s *Provider) ownedGames(ctx context.Context, refresh bool) ([]OwnedGame, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !refresh && s.ownedCache != nil && time.Since(s.ownedAt) < s.cfg.OwnedTTL {
		return s.ownedCache, s.ownedKind
	}
	games, err := s.owned.OwnedGames(ctx)
	kind := s.owned.Kind()
	if err != nil && s.owned != OwnedSource(s.local) {
		s.log.Warn("owned games: web api failed, falling back to local files", "err", err)
		var lerr error
		games, lerr = s.local.OwnedGames(ctx)
		kind = s.local.Kind()
		if lerr == nil && s.ownedCache != nil && len(s.ownedCache) > len(games) {
			// Keep a previous complete list rather than the partial one.
			games, kind = s.ownedCache, s.ownedKind
		}
	}
	s.ownedErr = err
	if games == nil && s.ownedCache != nil {
		return s.ownedCache, s.ownedKind
	}
	if games == nil {
		games = []OwnedGame{}
	}
	s.ownedCache, s.ownedAt, s.ownedKind = games, time.Now(), kind
	return games, kind
}

// Games merges owned games with installed manifests and download state.
func (s *Provider) Games(ctx context.Context, opts provider.ListOptions) ([]provider.Game, error) {
	s.ensureScanned()
	if opts.Refresh {
		if err := s.tracker.Scan(); err != nil {
			s.log.Warn("steam scan", "err", err)
		}
	}
	apps := s.tracker.Apps()
	owned, ownedKind := s.ownedGames(ctx, opts.Refresh)

	byID := map[uint32]*provider.Game{}
	for _, o := range owned {
		if looksLikeTool(o.AppID, o.Name) {
			continue
		}
		g := s.baseGame(o.AppID, o.Name)
		g.Owned = true
		g.PlaytimeMinutes = o.PlaytimeMinutes
		g.LastPlayed = unixTime(o.LastPlayed)
		g.InstallSize = o.InstallSize
		byID[o.AppID] = &g
	}
	for id, a := range apps {
		if looksLikeTool(id, a.Manifest.Name) {
			continue
		}
		g, ok := byID[id]
		if !ok {
			ng := s.baseGame(id, a.Manifest.Name)
			// Installed but missing from the owned list: family sharing,
			// free weekends, or a partial local list. Still playable.
			ng.Owned = ownedKind == "local"
			g = &ng
			byID[id] = g
		}
		s.applyApp(g, a)
	}
	for id := range byID {
		if d, ok := s.tracker.Pending(id); ok {
			g := byID[id]
			if !g.Installed || d.State == provider.StateUninstalling {
				g.State = d.State
				p := d.Progress
				g.Progress = &p
			}
		}
	}

	labels := s.libraryLabels()
	list := make([]*provider.Game, 0, len(byID))
	for _, g := range byID {
		if g.Installed {
			g.InstallSize = 0
		}
		if g.Library != "" {
			g.LibraryLabel = labels[normalizePath(g.Library)]
			if g.LibraryLabel == "" {
				g.LibraryLabel = g.Library
			}
		}
		list = append(list, g)
	}
	s.classify(list, func(id uint32) bool { g := byID[id]; return g != nil && g.Installed })
	out := make([]provider.Game, 0, len(byID))
	for _, g := range list {
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
		if a != b {
			return a < b
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// libraryLabels maps library paths (normalizePath) to their label in
// libraryfolders.vdf, for those that have one.
func (s *Provider) libraryLabels() map[string]string {
	out := map[string]string{}
	libs, err := LibraryFolders(s.cfg.Root, s.cfg.PathMap)
	if err != nil {
		return out
	}
	for _, l := range libs {
		if l.Label != "" {
			out[normalizePath(l.Path)] = l.Label
		}
	}
	return out
}

func (s *Provider) baseGame(id uint32, name string) provider.Game {
	if name == "" {
		name = fmt.Sprintf("Steam app %d", id)
	}
	base := fmt.Sprintf("%s/%d/", s.cfg.CDNBase, id)
	return provider.Game{
		Provider:   ProviderID,
		ID:         strconv.FormatUint(uint64(id), 10),
		Name:       name,
		State:      provider.StateNotInstalled,
		SteamAppID: id,
		Artwork: provider.Artwork{
			Portrait: base + "library_600x900.jpg",
			Hero:     base + "library_hero.jpg",
			Logo:     base + "logo.png",
			Header:   base + "header.jpg",
		},
	}
}

func (s *Provider) applyApp(g *provider.Game, a AppSnapshot) {
	m := a.Manifest
	if g.Name == "" || strings.HasPrefix(g.Name, "Steam app ") {
		g.Name = m.Name
	}
	g.Installed = m.Installed()
	g.State = a.State
	g.SizeOnDisk = m.SizeOnDisk
	g.Library = m.Library
	if m.InstallDir != "" {
		g.InstallDir = filepath.Join(m.Library, "steamapps", "common", m.InstallDir)
	}
	g.BuildID = m.BuildID
	g.LastUpdated = unixTime(m.LastUpdated)
	if lp := unixTime(m.LastPlayed); lp != nil && (g.LastPlayed == nil || lp.After(*g.LastPlayed)) {
		g.LastPlayed = lp
	}
	if a.Download != nil {
		p := a.Download.Progress
		g.Progress = &p
	}
}

func unixTime(sec int64) *time.Time {
	if sec <= 0 {
		return nil
	}
	t := time.Unix(sec, 0).UTC()
	return &t
}

// Known Steam tools that show up as installed apps but are not games.
var toolAppIDs = map[uint32]bool{
	228980:  true, // Steamworks Common Redistributables
	1070560: true, // Steam Linux Runtime 1.0 (scout)
	1391110: true, // Steam Linux Runtime 2.0 (soldier)
	1628350: true, // Steam Linux Runtime 3.0 (sniper)
	1826330: true, // Proton EasyAntiCheat Runtime
	1161040: true, // Proton BattlEye Runtime
}

func looksLikeTool(id uint32, name string) bool {
	if toolAppIDs[id] {
		return true
	}
	for _, p := range []string{"Proton ", "Steam Linux Runtime", "Steamworks Common", "Steamworks SDK"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

func parseAppID(id string) (uint32, error) {
	v, err := strconv.ParseUint(id, 10, 32)
	if err != nil || v == 0 {
		return 0, provider.ErrInvalidID
	}
	return uint32(v), nil
}

// Game returns one game.
func (s *Provider) Game(ctx context.Context, id string) (provider.Game, error) {
	appid, err := parseAppID(id)
	if err != nil {
		return provider.Game{}, err
	}
	games, err := s.Games(ctx, provider.ListOptions{})
	if err != nil {
		return provider.Game{}, err
	}
	want := strconv.FormatUint(uint64(appid), 10)
	for _, g := range games {
		if g.ID == want {
			return g, nil
		}
	}
	return provider.Game{}, provider.ErrNotFound
}

// Install asks the client to install appid and starts tracking it. Calling it
// again while the install is pending or running returns the current state.
// With Config.LibraryInstall, a game Steam does not know yet goes into a
// library chosen through a prompt (several libraries) or into the only one.
func (s *Provider) Install(ctx context.Context, id string) (provider.Download, error) {
	appid, err := parseAppID(id)
	if err != nil {
		return provider.Download{}, err
	}
	s.imu.Lock()
	defer s.imu.Unlock()
	s.ensureScanned()
	if a, ok := s.tracker.Apps()[appid]; ok {
		switch {
		case a.Download != nil:
			return *a.Download, nil
		case a.State == provider.StateInstalled:
			return provider.Download{}, provider.ErrAlreadyInstalled
		}
		// update_required: steam://install also starts the update.
	}
	if s.tracker.removing(appid) {
		return provider.Download{}, errRemoving
	}
	if d, ok := s.tracker.Pending(appid); ok && d.State != provider.StateUninstalling {
		return d, nil
	}
	name := s.nameOf(ctx, appid)
	if _, known := s.tracker.Apps()[appid]; !known {
		if d, handled, err := s.installChoice(ctx, appid, name); handled {
			return d, err
		}
	}
	return s.requestInstall(ctx, appid, name)
}

// requestInstall sends steam://install/<appid> (the client picks the
// library, or knows it for an update).
func (s *Provider) requestInstall(ctx context.Context, appid uint32, name string) (provider.Download, error) {
	if err := s.cfg.Launcher.Open(ctx, InstallURI(appid)); err != nil {
		if errors.Is(err, ErrNoLauncher) {
			return provider.Download{}, fmt.Errorf("%w: %v", provider.ErrUnavailable, err)
		}
		return provider.Download{}, err
	}
	s.log.Info("install requested", "appid", appid, "name", name, "launcher", s.cfg.Launcher.Name())
	d := s.tracker.Request(appid, name, false)
	s.cfg.Events.Publish(events.InstallRequested, d)
	return d, nil
}

// Uninstall asks the client to uninstall appid. The client normally asks for a
// confirmation; see LauncherConfig.ConfirmCmd.
func (s *Provider) Uninstall(ctx context.Context, id string) error {
	appid, err := parseAppID(id)
	if err != nil {
		return err
	}
	s.ensureScanned()
	a, ok := s.tracker.Apps()[appid]
	if !ok {
		return provider.ErrNotInstalled
	}
	if a.Download != nil && a.State != provider.StatePaused && a.State != provider.StateQueued {
		return provider.ErrBusy
	}
	if s.tracker.removing(appid) {
		return nil // already uninstalling
	}
	if s.removesFiles() {
		s.requestRemoval(a.Manifest, false)
		s.cfg.Events.Publish(events.UninstallRequested, events.GameRef{Provider: ProviderID, ID: id, Name: a.Manifest.Name})
		return nil
	}
	if err := s.cfg.Launcher.Open(ctx, UninstallURI(appid)); err != nil {
		if errors.Is(err, ErrNoLauncher) {
			return fmt.Errorf("%w: %v", provider.ErrUnavailable, err)
		}
		return err
	}
	s.log.Info("uninstall requested", "appid", appid, "name", a.Manifest.Name)
	s.tracker.Request(appid, a.Manifest.Name, true)
	s.cfg.Events.Publish(events.UninstallRequested, events.GameRef{Provider: ProviderID, ID: id, Name: a.Manifest.Name})
	return nil
}

// Cancel cancels an install. A request Steam has not picked up yet (no
// manifest) is simply dropped. A download in progress, queued or paused is
// cancelled by asking the client to uninstall the game, which removes the
// partial files (the client may ask for a confirmation, like any uninstall).
// An update of an installed game is not cancelled: that would uninstall it.
func (s *Provider) Cancel(ctx context.Context, id string) (provider.Download, error) {
	appid, err := parseAppID(id)
	if err != nil {
		return provider.Download{}, err
	}
	s.ensureScanned()
	if d, ok := s.tracker.DropRequest(appid); ok {
		s.cancelPrompt(appid) // after the drop: the prompt waiter finds nothing to drop
		s.log.Info("install request cancelled", "appid", appid, "name", d.Name)
		s.cfg.Events.Publish(events.InstallCancelled, events.GameRef{Provider: ProviderID, ID: id, Name: d.Name})
		return d, nil
	}
	if d, ok := s.tracker.cancelling(appid); ok {
		return d, nil // already cancelling
	}
	a, ok := s.tracker.Apps()[appid]
	if !ok || a.Download == nil || a.State == provider.StateUninstalling {
		return provider.Download{}, provider.ErrNotDownloading
	}
	if a.Manifest.Installed() {
		return provider.Download{}, fmt.Errorf("%w: cancelling the update of an installed game would uninstall it; pause it in Steam instead", provider.ErrBusy)
	}
	if s.removesFiles() {
		return s.requestRemoval(a.Manifest, true), nil
	}
	if err := s.cfg.Launcher.Open(ctx, UninstallURI(appid)); err != nil {
		if errors.Is(err, ErrNoLauncher) {
			return provider.Download{}, fmt.Errorf("%w: %v", provider.ErrUnavailable, err)
		}
		return provider.Download{}, err
	}
	s.log.Info("install cancel requested (uninstall of the partial download)", "appid", appid, "name", a.Manifest.Name)
	d := s.tracker.RequestCancel(appid, a.Manifest.Name)
	return d, nil
}

func (s *Provider) nameOf(ctx context.Context, appid uint32) string {
	owned, _ := s.ownedGames(ctx, false)
	for _, o := range owned {
		if o.AppID == appid {
			return o.Name
		}
	}
	if info, err := s.appInfo(appid); err == nil && info.Name != "" {
		return info.Name
	}
	return fmt.Sprintf("Steam app %d", appid)
}

// Downloads lists active operations.
func (s *Provider) Downloads() []provider.Download { return s.tracker.Downloads() }

// diskUsage reads the free space of a library (replaced in tests).
var diskUsage = sysinfo.Disk

// Libraries lists library folders with disk usage.
func (s *Provider) Libraries(ctx context.Context) ([]provider.Library, error) {
	s.ensureScanned()
	libs, _ := s.tracker.Libraries()
	counts := map[string]int{}
	used := map[string]int64{}
	for _, a := range s.tracker.Apps() {
		counts[a.Manifest.Library]++
		used[a.Manifest.Library] += a.Manifest.SizeOnDisk
	}
	out := make([]provider.Library, 0, len(libs))
	for _, l := range libs {
		cl := provider.Library{Provider: ProviderID, Path: l.Path, Label: l.Label, Games: counts[l.Path], UsedBytes: used[l.Path]}
		if du, err := diskUsage(l.Path); err == nil {
			cl.TotalBytes, cl.FreeBytes, cl.DiskID = du.TotalBytes, du.FreeBytes, du.ID
		} else {
			cl.Error = err.Error()
		}
		out = append(out, cl)
	}
	return out, nil
}

// Status is the Steam section of /v1/system.
type Status struct {
	Root        string `json:"root"`
	Launcher    string `json:"launcher"`
	OwnedSource string `json:"owned_source"`
	OwnedCount  int    `json:"owned_count"`
	OwnedError  string `json:"owned_error,omitempty"`
	User        string `json:"user,omitempty"`
	ClientPID   int    `json:"client_pid,omitempty"`
}

func (s *Provider) Status(ctx context.Context) any {
	owned, _ := s.ownedGames(ctx, false)
	s.mu.Lock()
	st := Status{
		Root:        s.cfg.Root,
		Launcher:    s.cfg.Launcher.Name(),
		OwnedSource: s.ownedKind,
		OwnedCount:  len(owned),
	}
	if s.ownedErr != nil {
		st.OwnedError = s.ownedErr.Error()
	}
	s.mu.Unlock()
	if u, err := CurrentUser(s.cfg.Root, s.cfg.SteamID64); err == nil {
		st.User = u.PersonaName
	}
	st.ClientPID = clientPID()
	return st
}

// clientPID reads ~/.steam/steam.pid (Linux). The process may live in another
// PID namespace (sidecar), so this only says the client wrote its pid file.
func clientPID() int {
	b, err := os.ReadFile(filepath.Join(homeDir(), ".steam", "steam.pid"))
	if err != nil {
		return 0
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return pid
}
