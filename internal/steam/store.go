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

	"github.com/NicolasGuilloux/sunlight/internal/catalog"
	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/sysinfo"
)

// StoreName is the store identifier used in the API ("/v1/games/steam/570").
const StoreName = "steam"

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
}

// Store implements catalog.Store for Steam.
type Store struct {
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
}

// New creates the store. The Steam root must exist.
func New(cfg Config) (*Store, error) {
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
	if cfg.Launcher == nil {
		return nil, errors.New("steam: a launcher is required")
	}
	s := &Store{cfg: cfg, log: cfg.Log}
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
func (s *Store) Tracker() *Tracker { return s.tracker }

// Root returns the Steam root in use.
func (s *Store) Root() string { return s.cfg.Root }

// Run polls the libraries until ctx is cancelled.
func (s *Store) Run(ctx context.Context) { s.tracker.Run(ctx) }

func (s *Store) Name() string { return StoreName }

func (s *Store) ensureScanned() {
	if !s.tracker.Scanned() {
		if err := s.tracker.Scan(); err != nil {
			s.log.Warn("steam scan", "err", err)
		}
	}
}

// ownedGames returns the cached owned list, refreshing it when stale. A Web
// API failure falls back to the local files so the library never goes empty.
func (s *Store) ownedGames(ctx context.Context, refresh bool) ([]OwnedGame, string) {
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
func (s *Store) Games(ctx context.Context, opts catalog.ListOptions) ([]catalog.Game, error) {
	s.ensureScanned()
	if opts.Refresh {
		if err := s.tracker.Scan(); err != nil {
			s.log.Warn("steam scan", "err", err)
		}
	}
	apps := s.tracker.Apps()
	owned, ownedKind := s.ownedGames(ctx, opts.Refresh)

	byID := map[uint32]*catalog.Game{}
	for _, o := range owned {
		if looksLikeTool(o.AppID, o.Name) {
			continue
		}
		g := s.baseGame(o.AppID, o.Name)
		g.Owned = true
		g.PlaytimeMinutes = o.PlaytimeMinutes
		g.LastPlayed = unixTime(o.LastPlayed)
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
			if !g.Installed || d.State == catalog.StateUninstalling {
				g.State = d.State
				p := d.Progress
				g.Progress = &p
			}
		}
	}

	out := make([]catalog.Game, 0, len(byID))
	for _, g := range byID {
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

func (s *Store) baseGame(id uint32, name string) catalog.Game {
	if name == "" {
		name = fmt.Sprintf("Steam app %d", id)
	}
	base := fmt.Sprintf("%s/%d/", s.cfg.CDNBase, id)
	return catalog.Game{
		Store: StoreName,
		ID:    strconv.FormatUint(uint64(id), 10),
		Name:  name,
		State: catalog.StateNotInstalled,
		Artwork: catalog.Artwork{
			Portrait: base + "library_600x900.jpg",
			Hero:     base + "library_hero.jpg",
			Logo:     base + "logo.png",
			Header:   base + "header.jpg",
		},
	}
}

func (s *Store) applyApp(g *catalog.Game, a AppSnapshot) {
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
		return 0, catalog.ErrInvalidID
	}
	return uint32(v), nil
}

// Game returns one game.
func (s *Store) Game(ctx context.Context, id string) (catalog.Game, error) {
	appid, err := parseAppID(id)
	if err != nil {
		return catalog.Game{}, err
	}
	games, err := s.Games(ctx, catalog.ListOptions{})
	if err != nil {
		return catalog.Game{}, err
	}
	want := strconv.FormatUint(uint64(appid), 10)
	for _, g := range games {
		if g.ID == want {
			return g, nil
		}
	}
	return catalog.Game{}, catalog.ErrNotFound
}

// Install asks the client to install appid and starts tracking it. Calling it
// again while the install is pending or running returns the current state.
func (s *Store) Install(ctx context.Context, id string) (catalog.Download, error) {
	appid, err := parseAppID(id)
	if err != nil {
		return catalog.Download{}, err
	}
	s.ensureScanned()
	if a, ok := s.tracker.Apps()[appid]; ok {
		switch {
		case a.Download != nil:
			return *a.Download, nil
		case a.State == catalog.StateInstalled:
			return catalog.Download{}, catalog.ErrAlreadyInstalled
		}
		// update_required: steam://install also starts the update.
	}
	if d, ok := s.tracker.Pending(appid); ok && d.State != catalog.StateUninstalling {
		return d, nil
	}
	name := s.nameOf(ctx, appid)
	if err := s.cfg.Launcher.Open(ctx, InstallURI(appid)); err != nil {
		if errors.Is(err, ErrNoLauncher) {
			return catalog.Download{}, fmt.Errorf("%w: %v", catalog.ErrUnavailable, err)
		}
		return catalog.Download{}, err
	}
	s.log.Info("install requested", "appid", appid, "name", name, "launcher", s.cfg.Launcher.Name())
	d := s.tracker.Request(appid, name, false)
	s.cfg.Events.Publish(events.InstallRequested, d)
	return d, nil
}

// Uninstall asks the client to uninstall appid. The client normally asks for a
// confirmation; see LauncherConfig.ConfirmCmd.
func (s *Store) Uninstall(ctx context.Context, id string) error {
	appid, err := parseAppID(id)
	if err != nil {
		return err
	}
	s.ensureScanned()
	a, ok := s.tracker.Apps()[appid]
	if !ok {
		return catalog.ErrNotInstalled
	}
	if a.Download != nil && a.State != catalog.StatePaused && a.State != catalog.StateQueued {
		return catalog.ErrBusy
	}
	if err := s.cfg.Launcher.Open(ctx, UninstallURI(appid)); err != nil {
		if errors.Is(err, ErrNoLauncher) {
			return fmt.Errorf("%w: %v", catalog.ErrUnavailable, err)
		}
		return err
	}
	s.log.Info("uninstall requested", "appid", appid, "name", a.Manifest.Name)
	s.tracker.Request(appid, a.Manifest.Name, true)
	s.cfg.Events.Publish(events.UninstallRequested, events.GameRef{Store: StoreName, ID: id, Name: a.Manifest.Name})
	return nil
}

func (s *Store) nameOf(ctx context.Context, appid uint32) string {
	owned, _ := s.ownedGames(ctx, false)
	for _, o := range owned {
		if o.AppID == appid {
			return o.Name
		}
	}
	return fmt.Sprintf("Steam app %d", appid)
}

// Downloads lists active operations.
func (s *Store) Downloads() []catalog.Download { return s.tracker.Downloads() }

// Libraries lists library folders with disk usage.
func (s *Store) Libraries(ctx context.Context) ([]catalog.Library, error) {
	s.ensureScanned()
	libs, _ := s.tracker.Libraries()
	counts := map[string]int{}
	for _, a := range s.tracker.Apps() {
		counts[a.Manifest.Library]++
	}
	out := make([]catalog.Library, 0, len(libs))
	for _, l := range libs {
		cl := catalog.Library{Store: StoreName, Path: l.Path, Label: l.Label, Games: counts[l.Path]}
		if du, err := sysinfo.Disk(l.Path); err == nil {
			cl.TotalBytes, cl.FreeBytes = du.TotalBytes, du.FreeBytes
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

func (s *Store) Status(ctx context.Context) any {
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
