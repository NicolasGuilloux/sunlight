package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/activity"
	"github.com/NicolasGuilloux/sunlight/internal/api"
	"github.com/NicolasGuilloux/sunlight/internal/artwork"
	"github.com/NicolasGuilloux/sunlight/internal/auth"
	"github.com/NicolasGuilloux/sunlight/internal/cache"
	"github.com/NicolasGuilloux/sunlight/internal/custom"
	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/lichii"
	"github.com/NicolasGuilloux/sunlight/internal/logbuf"
	"github.com/NicolasGuilloux/sunlight/internal/marks"
	"github.com/NicolasGuilloux/sunlight/internal/mcp"
	"github.com/NicolasGuilloux/sunlight/internal/mdns"
	"github.com/NicolasGuilloux/sunlight/internal/metadata"
	"github.com/NicolasGuilloux/sunlight/internal/overrides"
	"github.com/NicolasGuilloux/sunlight/internal/prompt"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
	"github.com/NicolasGuilloux/sunlight/internal/ready"
	"github.com/NicolasGuilloux/sunlight/internal/service"
	"github.com/NicolasGuilloux/sunlight/internal/session"
	"github.com/NicolasGuilloux/sunlight/internal/settings"
	"github.com/NicolasGuilloux/sunlight/internal/shortcuts"
	"github.com/NicolasGuilloux/sunlight/internal/steam"
	"github.com/NicolasGuilloux/sunlight/internal/sunshine"
	"github.com/NicolasGuilloux/sunlight/internal/tlscert"
	"github.com/NicolasGuilloux/sunlight/internal/version"
	"github.com/NicolasGuilloux/sunlight/internal/web"
)

// DefaultPort stays clear of Sunshine's ports (47984-48010).
const DefaultPort = 47900

type serveConfig struct {
	Listen          string
	DataDir         string
	Name            string
	LogLevel        string
	Steam           bool
	SteamRoot       string
	SteamAPIKey     string
	SteamID         string
	PathMap         string
	Launcher        string
	SteamCmd        string
	SteamPipe       string
	AgentSocket     string
	ConfirmCmd      string
	ConfirmDelay    time.Duration
	AllowCIDR       string
	AllowAny        bool
	MDNS            bool
	SunshineState   string
	SunshineConfig  string
	SunshineDir     string
	SunshineRestart string
	TLSFromSunshine string
	ExportBinary    string
	ControlSocket   string
	SunshineApp     string
	ReadyTimeout    time.Duration
	HideCursor      time.Duration
	SteamLaunchArgs string
	SteamEngineRes  string
	SteamUnityRes   bool
	// SteamResEngines: --steam-engine-resolution without Unity when
	// --steam-unity-resolution is false
	SteamResEngines   []steam.Engine
	SteamGamescope    bool
	SteamGamescopeCmd string
	SteamLibInstall   string
	SteamUninstall    string
	SteamRestartCmd   string
	SteamAckTimeout   time.Duration
	SGDBKey           string
	IGDBClientID      string
	IGDBSecret        string
	ArtworkPrefer     string
	Language          string
	Web               bool
	WebPassword       string
	HideConsole       bool
	LogFile           string
	MCP               bool
	MCPListen         string
}

func parseServe(args []string) (serveConfig, error) {
	var c serveConfig
	f := newFlags("serve")
	host, _ := os.Hostname()
	f.String(&c.Listen, "listen", fmt.Sprintf(":%d", DefaultPort), "HTTPS listen address")
	f.String(&c.DataDir, "data-dir", defaultDataDir(), "directory for the certificate, tokens and admin file")
	f.String(&c.Name, "name", host, "name shown to Moonshine")
	f.String(&c.LogLevel, "log-level", "info", "debug, info, warn or error")
	f.Bool(&c.Steam, "steam", true, "Steam provider: Steam games and the Big Picture shortcut (also off when no Steam installation is found)")
	f.String(&c.SteamRoot, "steam-root", "", "Steam root directory (auto-detected when empty)")
	readKey := f.Secret(&c.SteamAPIKey, "steam-api-key", "Steam Web API key, enables the complete owned games list")
	f.String(&c.SteamID, "steam-id", "", "SteamID64 of the account (default: most recent login on this PC)")
	f.String(&c.PathMap, "path-map", "", "comma-separated FROM=TO prefixes to translate library paths (sidecar)")
	f.String(&c.Launcher, "launcher", steam.ModeAuto, "how to reach the Steam client: auto, exec, pipe or agent")
	f.String(&c.SteamCmd, "steam-cmd", "", "Steam client command for exec mode (default steam / steam.exe)")
	f.String(&c.SteamPipe, "steam-pipe", "", "Steam IPC pipe for pipe mode (default ~/.steam/steam.pipe)")
	f.String(&c.AgentSocket, "agent-socket", "", "Unix socket of `sunlight agent` (agent and auto modes)")
	f.String(&c.ConfirmCmd, "confirm-cmd", "", "shell command run after install/uninstall to accept the client dialog")
	f.Duration(&c.ConfirmDelay, "confirm-delay", 3*time.Second, "delay before --confirm-cmd")
	f.String(&c.AllowCIDR, "allow-cidr", "", "extra comma-separated networks allowed besides the LAN (e.g. 100.64.0.0/10 for Tailscale)")
	f.Bool(&c.AllowAny, "allow-any", false, "accept clients from any address (not recommended)")
	f.Bool(&c.MDNS, "mdns", true, "advertise _moonshine._tcp over mDNS")
	f.String(&c.SunshineState, "sunshine-state", "", "path to sunshine_state.json: Sunshine's unique id and paired clients (default: found in Sunshine's config directory)")
	f.String(&c.SunshineRestart, "sunshine-restart-cmd", "", "shell command that restarts Sunshine (POST /v1/sunshine/restart, never while it streams or runs an app); default: systemctl restart steam-headless-sunshine, else systemctl --user restart sunshine, when that unit exists (on Windows: the SunshineService service, when this account may restart it); none disables restarts")
	f.String(&c.SunshineConfig, "sunshine-config", "", "Sunshine's sunshine.conf or config directory (default: ~/.config/sunshine, C:\\Program Files\\Sunshine\\config, ...)")
	f.String(&c.SunshineDir, "sunshine-dir", "", "Sunshine's config directory, where the relative paths of sunshine.conf point, when --sunshine-config is a file elsewhere (NixOS: ~/.config/sunshine); default: the directory of --sunshine-config")
	f.String(&c.TLSFromSunshine, "tls-from-sunshine", tlscert.SunshineAuto, "serve Sunshine's certificate so Moonlight-paired devices connect without a PIN: auto (when readable), on (required) or off")
	f.String(&c.ExportBinary, "export-binary", "", "copy this executable to a path at startup (to run `sunlight agent` from a shared volume)")
	f.String(&c.ControlSocket, "control-socket", "", "Unix socket where `sunlight launch` and `sunlight stop` reach the server (default <data-dir>/control.sock)")
	f.String(&c.SunshineApp, "sunshine-app", "Sunlight", "name of the Sunshine app whose command is `sunlight launch` (returned to Moonshine)")
	f.Duration(&c.HideCursor, "hide-idle-cursor", 3*time.Second, "hide the X cursor while a game runs once the pointer has not moved for this long, whatever input events the stream client sends (0 disables)")
	f.Duration(&c.ReadyTimeout, "ready-timeout", session.DefaultReadyTimeout, "how long ready detection waits for a launched game before giving up (game.ready reason timeout); a game's ready.timeout_seconds wins")
	f.String(&c.SteamLibInstall, "steam-library-install", steam.LibraryInstallOff, "how a Steam install goes into a chosen library: off (Steam's own dialog on the PC) or manifest (stub manifest, then a Steam client restart once no game runs; enables the library prompt and install_library)")
	f.String(&c.SteamUninstall, "steam-uninstall", steam.UninstallAuto, "how a Steam uninstall (and the cancel of a download) happens: dialog (steam://uninstall, Steam asks on the PC), restart (Sunlight removes the game while it restarts the Steam client once no game or stream runs, no dialog) or auto (restart with --steam-library-install manifest, else dialog)")
	f.Duration(&c.SteamAckTimeout, "steam-ack-timeout", 25*time.Second, "how long a Steam launch waits for the running client to log the command before failing with \"Steam did not start the game\" (Linux; 0 disables)")
	f.String(&c.SteamRestartCmd, "steam-restart-cmd", "", "shell command restarting the Steam client for --steam-library-install manifest (default: steam -shutdown, then wait for the client to come back, else steam -silent)")
	f.String(&c.SteamLaunchArgs, "steam-launch-args", "", "arguments added to every Steam game launch, with {width} {height} {fps} {hdr} {resolution} from the Sunshine stream")
	f.String(&c.SteamEngineRes, "steam-engine-resolution", "all", "start the Steam games made with these engines at the stream resolution, over the resolution they saved: all, none, or a list of unity,unreal,source,godot")
	f.Bool(&c.SteamUnityRes, "steam-unity-resolution", true, "false leaves Unity out of --steam-engine-resolution")
	f.Bool(&c.SteamGamescope, "steam-gamescope", false, "run the Steam games launched during a stream inside --steam-gamescope-cmd (Linux; the Steam client must run with STEAM_GAME_LAUNCH_SHELL set to a script running `sunlight steam-launch-shell`)")
	f.String(&c.SteamGamescopeCmd, "steam-gamescope-cmd", "gamescope -W {width} -H {height} -w {width} -h {height} -r {fps} -f", "command of --steam-gamescope, with {width} {height} {fps} {hdr} {resolution} from the Sunshine stream")
	readSGDB := f.Secret(&c.SGDBKey, "steamgriddb-api-key", "SteamGridDB API key, enables SteamGridDB artwork for every provider")
	f.String(&c.IGDBClientID, "igdb-client-id", "", "Twitch client id for IGDB game metadata (can also be set in the web UI)")
	readIGDB := f.Secret(&c.IGDBSecret, "igdb-client-secret", "Twitch client secret for IGDB game metadata")
	f.String(&c.ArtworkPrefer, "artwork-prefer", string(provider.PreferShared), "which artwork wins when both exist: steamgriddb or provider")
	f.String(&c.Language, "language", "en", "default language of game descriptions (ISO 639-1); clients can ask for another one")
	f.Bool(&c.Web, "web", true, "serve the web UI on the same address")
	readWebPw := f.Secret(&c.WebPassword, "web-password", "web UI password (otherwise generated on first start and kept hashed in the data dir)")
	f.Bool(&c.HideConsole, "hide-console", false, "Windows: close the console window (used by the scheduled task); logs go to --log-file")
	f.String(&c.LogFile, "log-file", "", "also write logs to this file (default <data-dir>/sunlight.log with --hide-console)")
	f.Bool(&c.MCP, "mcp", true, "serve the MCP endpoint for AI assistants (/mcp, with tokens from the web UI)")
	f.String(&c.MCPListen, "mcp-listen", fmt.Sprintf(":%d", DefaultPort+1), "plain HTTP address of the MCP endpoint (http://<pc>:47901/mcp), for MCP clients that refuse the self-signed certificate; empty disables it")
	if err := f.Parse(args); err != nil {
		return c, err
	}
	if c.ControlSocket == "" {
		c.ControlSocket = filepath.Join(c.DataDir, "control.sock")
	}
	engines, err := steam.ParseEngines(c.SteamEngineRes)
	if err != nil {
		return c, fmt.Errorf("--steam-engine-resolution: %w", err)
	}
	if !c.SteamUnityRes {
		engines = slices.DeleteFunc(engines, func(e steam.Engine) bool { return e == steam.EngineUnity })
	}
	c.SteamResEngines = engines
	switch provider.ArtworkPreference(c.ArtworkPrefer) {
	case provider.PreferShared, provider.PreferProvider:
	default:
		return c, fmt.Errorf("--artwork-prefer: want steamgriddb or provider, got %q", c.ArtworkPrefer)
	}
	if err := readKey(); err != nil {
		return c, err
	}
	if err := readWebPw(); err != nil {
		return c, err
	}
	if err := readIGDB(); err != nil {
		return c, err
	}
	if c.HideConsole && c.LogFile == "" {
		c.LogFile = filepath.Join(c.DataDir, "sunlight.log")
	}
	return c, readSGDB()
}

// gamescope is the command of steam.Config.Gamescope: empty without
// --steam-gamescope.
func (c serveConfig) gamescope() string {
	if !c.SteamGamescope {
		return ""
	}
	return c.SteamGamescopeCmd
}

// settings is the configuration shown in the web UI, secrets redacted.
// The service keys come from the settings store (flags or web UI).
func (c serveConfig) settings(store *settings.Store) map[string]any {
	set := func(v string) any {
		if v == "" {
			return false
		}
		return "set"
	}
	return map[string]any{
		"listen": c.Listen, "data_dir": c.DataDir, "name": c.Name, "log_level": c.LogLevel,
		"steam": c.Steam, "steam_root": c.SteamRoot, "steam_api_key": set(c.SteamAPIKey), "steam_id": c.SteamID,
		"path_map": c.PathMap, "launcher": c.Launcher, "steam_cmd": c.SteamCmd, "agent_socket": c.AgentSocket,
		"confirm_cmd": c.ConfirmCmd, "confirm_delay": c.ConfirmDelay.String(), "allow_cidr": c.AllowCIDR,
		"allow_any": c.AllowAny, "mdns": c.MDNS, "sunshine_state": c.SunshineState, "sunshine_config": c.SunshineConfig, "sunshine_dir": c.SunshineDir, "sunshine_restart_cmd": c.SunshineRestart, "tls_from_sunshine": c.TLSFromSunshine, "control_socket": c.ControlSocket, "sunshine_app": c.SunshineApp, "ready_timeout": c.ReadyTimeout.String(), "hide_idle_cursor": c.HideCursor.String(),
		"steam_launch_args": c.SteamLaunchArgs, "steam_engine_resolution": c.SteamResEngines, "steam_unity_resolution": c.SteamUnityRes, "steam_gamescope": c.SteamGamescope, "steam_gamescope_cmd": c.SteamGamescopeCmd, "steam_library_install": c.SteamLibInstall, "steam_uninstall": c.SteamUninstall, "steamgriddb_api_key": set(store.Get().SteamGridDBKey),
		"igdb":           set(store.Get().IGDBClientID),
		"artwork_prefer": c.ArtworkPrefer, "language": c.Language, "web": c.Web, "log_file": c.LogFile, "mcp": c.MCP, "mcp_listen": c.MCPListen,
	}
}

func runServe(args []string) error {
	cfg, err := parseServe(args)
	if err != nil {
		if errors.Is(err, flagHelp) {
			return nil
		}
		return err
	}
	ring := &logbuf.Ring{Size: 1000}
	writers := []io.Writer{ring}
	if cfg.HideConsole {
		hideConsole()
	} else {
		writers = append(writers, os.Stderr)
	}
	if cfg.LogFile != "" {
		f, err := openLogFile(cfg.LogFile)
		if err != nil {
			return fmt.Errorf("--log-file: %w", err)
		}
		defer f.Close()
		writers = append(writers, f)
	}
	log := newLoggerTo(cfg.LogLevel, io.MultiWriter(writers...))
	return service.Run("Sunlight", func(ctx context.Context) error { return serve(ctx, cfg, log, ring) })
}

func serve(ctx context.Context, cfg serveConfig, log *slog.Logger, ring *logbuf.Ring) error {
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return err
	}
	if cfg.ExportBinary != "" {
		if err := exportBinary(cfg.ExportBinary); err != nil {
			log.Warn("export binary", "err", err)
		} else {
			log.Info("exported binary for the agent", "path", cfg.ExportBinary)
		}
	}

	var allowed []*net.IPNet
	for _, c := range splitList(cfg.AllowCIDR) {
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			return fmt.Errorf("--allow-cidr: %w", err)
		}
		allowed = append(allowed, n)
	}
	pm, err := steam.ParsePathMap(splitList(cfg.PathMap))
	if err != nil {
		return err
	}

	broker := events.NewBroker()
	webCache := &cache.Dir{Path: filepath.Join(cfg.DataDir, "cache")}
	steamRoot, err := detectSteam(cfg.Steam, cfg.SteamRoot)
	if err != nil {
		return err
	}
	var (
		st       *steam.Provider // nil without Steam
		launcher steam.Launcher
	)
	providers := []provider.Provider{}
	if steamRoot != "" {
		launcher, err = steam.NewLauncher(steam.LauncherConfig{
			Mode:         cfg.Launcher,
			Root:         steamRoot,
			SteamCmd:     cfg.SteamCmd,
			Pipe:         cfg.SteamPipe,
			AgentSocket:  cfg.AgentSocket,
			ConfirmCmd:   cfg.ConfirmCmd,
			ConfirmDelay: cfg.ConfirmDelay,
			Log:          log,
		})
		if err != nil {
			return err
		}
		st, err = steam.New(steam.Config{
			Root:              steamRoot,
			PathMap:           pm,
			WebAPIKey:         cfg.SteamAPIKey,
			SteamID64:         cfg.SteamID,
			Launcher:          launcher,
			Events:            broker,
			Log:               log,
			ClientCmd:         cfg.SteamCmd,
			LaunchArgs:        cfg.SteamLaunchArgs,
			ResolutionEngines: cfg.SteamResEngines,
			Gamescope:         cfg.gamescope(),
			LibraryInstall:    cfg.SteamLibInstall,
			Uninstall:         cfg.SteamUninstall,
			RestartCmd:        cfg.SteamRestartCmd,
			AckTimeout:        ackTimeout(cfg.SteamAckTimeout),
			Cache:             webCache,
			Language:          cfg.Language,
		})
		if err != nil {
			return err
		}
		providers = append(providers, st)
		log.Info("steam found", "root", st.Root(), "launcher", launcher.Name(), "web_api", cfg.SteamAPIKey != "")
	} else if cfg.Steam {
		log.Warn("no Steam installation found: running without the Steam provider (set --steam-root, or --steam=false to silence this)")
	} else {
		log.Info("steam provider disabled (--steam=false)")
	}

	// Built-in shortcuts: the desktop, and Steam Big Picture with Steam.
	system := newShortcuts(cfg.Language, st)
	providers = append(providers, system)
	registry, err := provider.NewRegistry(providers...)
	if err != nil {
		return err
	}
	registry.Log = log
	registry.DefaultLanguage = cfg.Language

	// Custom providers: games added by hand, Lichii, providers sent over MCP.
	home, _ := os.UserHomeDir()
	customs := &custom.Manager{
		Dir:      filepath.Join(cfg.DataDir, "providers"),
		Registry: registry,
		Env:      custom.Env{Home: home, SteamRoot: steamRoot, Log: log},
		Types:    map[string]custom.Type{lichii.TypeName: lichii.Type()},
		Reserved: func(id string) bool { return id == steam.ProviderID || id == shortcuts.ProviderID },
		OnChange: func() { broker.Publish(events.LibraryChanged, nil) },
	}
	if err := customs.Load(); err != nil {
		return fmt.Errorf("custom providers: %w", err)
	}
	// Service keys: flags and environment win, the web UI sets the others.
	store, err := settings.Open(filepath.Join(cfg.DataDir, "settings.json"), settings.Values{
		SteamGridDBKey: cfg.SGDBKey, IGDBClientID: cfg.IGDBClientID, IGDBClientSecret: cfg.IGDBSecret})
	if err != nil {
		return err
	}
	registry.ArtworkPrefer = provider.ArtworkPreference(cfg.ArtworkPrefer)
	sgdb := &artwork.SteamGridDB{KeyFunc: func() string { return store.Get().SteamGridDBKey }}
	artRes := &artwork.Resolver{Client: sgdb, Cache: webCache, Events: broker, Log: log}
	registry.Artwork = artRes // ignored while no key is set
	go artRes.Run(ctx)
	igdb := &metadata.IGDB{Credentials: func() (string, string) {
		v := store.Get()
		return v.IGDBClientID, v.IGDBClientSecret
	}}
	var metaSources []metadata.Source
	if st != nil { // Steam store details need the Steam provider's cache
		metaSources = append(metaSources, &metadata.SteamStore{Details: func(ctx context.Context, appid uint32, lang string) (provider.Details, error) {
			return st.Details(ctx, strconv.FormatUint(uint64(appid), 10), lang)
		}})
	}
	metaSources = append(metaSources, igdb)
	metaRes := &metadata.Resolver{
		Sources: metaSources,
		Cache:   webCache, Events: broker, Log: log,
	}
	registry.Metadata = metaRes
	go metaRes.Run(ctx)
	store.Checks = settings.Checks{SteamGridDB: sgdb.Check, IGDB: igdb.Check}
	store.OnChange = func(v settings.Values) {
		log.Info("service keys changed", "steamgriddb", v.SteamGridDBKey != "", "igdb", v.IGDBClientID != "")
		broker.Publish(events.LibraryChanged, nil) // clients refetch: artwork and metadata get queued
	}
	log.Info("artwork and metadata", "steamgriddb", store.Get().SteamGridDBKey != "", "igdb", igdb.Enabled(), "prefer", cfg.ArtworkPrefer)
	registry.Run(ctx)

	// Sessions: `sunlight launch` (run by Sunshine) asks for launch plans on
	// the control socket.
	runner := &session.Runner{Log: log}
	sessions := &session.Manager{
		Planner:        registry,
		Events:         broker,
		Log:            log,
		ReadyTimeout:   cfg.ReadyTimeout,
		HideIdleCursor: cfg.HideCursor,
		LocalStop: func(ctx context.Context, plan provider.LaunchPlan) (bool, error) {
			if handled, found, err := shortcuts.StopOrphan(ctx, plan, openURI(launcher)); handled {
				return found, err
			}
			return runner.Stop(plan)
		},
	}
	registry.Sessions = sessions
	history, err := activity.Open(filepath.Join(cfg.DataDir, "activity.json"))
	if err != nil {
		return fmt.Errorf("play history: %w", err)
	}
	registry.History = history
	gameMarks, err := marks.Open(filepath.Join(cfg.DataDir, "marks.json"))
	if err != nil {
		return fmt.Errorf("marks: %w", err)
	}
	registry.Marks = gameMarks
	// Prompts: questions providers ask during an operation (the Steam
	// library of an install...), answered from any client.
	prompts := prompt.NewManager(broker, cfg.Language, log)
	registry.SetPrompter(prompts)
	gameOverrides, err := overrides.Open(filepath.Join(cfg.DataDir, "overrides.json"))
	if err != nil {
		return fmt.Errorf("overrides: %w", err)
	}
	registry.Overrides = gameOverrides
	registry.Readies = gameOverrides
	readyStore := &ready.Store{Dir: filepath.Join(cfg.DataDir, "ready"), Log: log}
	registry.PrepareReady = readyStore.Prepare
	sessions.OnEnd = history.OnEnd(broker, log)
	ctlLn, err := session.Listen(cfg.ControlSocket)
	if err != nil {
		return fmt.Errorf("control socket: %w", err)
	}
	go func() {
		if err := sessions.Serve(ctx, ctlLn); err != nil {
			log.Error("control socket", "err", err)
		}
	}()
	log.Info("control socket ready for `sunlight launch`", "socket", cfg.ControlSocket)

	authm, err := auth.Open(filepath.Join(cfg.DataDir, "state.json"))
	if err != nil {
		return err
	}
	// Sunshine pairing: serve Sunshine's certificate and accept the client
	// certificates of the devices paired with it (files only read).
	sunPaths, sunFound := sunshine.Locate(cfg.SunshineConfig, cfg.SunshineDir, cfg.SunshineState, steamRoot)
	if st != nil {
		var stream *sunshine.StreamWatch
		if sunFound {
			stream = &sunshine.StreamWatch{ConfigDir: sunPaths.ConfigDir, ConfigFile: sunPaths.ConfigFile}
		}
		st.SetBusy(steamBusy(sessions, stream))
	}
	var sunDevices *sunshine.Devices
	if sunFound {
		sunDevices = sunshine.OpenDevices(sunPaths.State, log)
		go sunDevices.Run(ctx, 2*time.Second)
	}
	tlsSrc, err := tlscert.NewSource(cfg.TLSFromSunshine, sunPaths.Cert, sunPaths.Key,
		func() (tls.Certificate, error) { return tlscert.LoadOrCreate(cfg.DataDir, cfg.Name) }, log)
	if err != nil {
		return err
	}
	go tlsSrc.Run(ctx, 10*time.Second)
	sunshineID := ""
	if sunDevices != nil {
		sunshineID = sunDevices.UniqueID()
	}
	if sunshineID == "" {
		sunshineID = readSunshineID(cfg.SunshineState, steamRoot)
	}
	if sunFound {
		enabled := 0
		for _, d := range sunDevices.List() {
			if d.Enabled {
				enabled++
			}
		}
		log.Info("sunshine pairing", "config_dir", sunPaths.ConfigDir, "state", sunPaths.State,
			"state_readable", sunDevices.Readable(), "paired_devices", enabled,
			"tls_source", tlsSrc.Kind(), "active", tlsSrc.Kind() == tlscert.KindSunshine && sunDevices.Readable())
	} else {
		log.Info("sunshine pairing off: Sunshine's config directory was not found (see --sunshine-config)")
	}

	srv := &api.Server{
		Language:     cfg.Language,
		Ready:        readyStore,
		ReadyTimeout: cfg.ReadyTimeout,
		Providers:    registry,
		Sessions:     sessions,
		History:      history,
		Marks:        gameMarks,
		Prompts:      prompts,
		Overrides:    gameOverrides,
		SteamGridDB:  sgdb,
		IGDB:         igdb,
		SunshineApp:  cfg.SunshineApp,
		Auth:         authm,
		TLS:          tlsSrc,
		Events:       broker,
		Log:          log,
		Info:         api.Info{Name: cfg.Name, ID: authm.ServerID(), Fingerprint: tlsSrc.Fingerprint(), SunshineID: sunshineID},
		AdminToken:   auth.NewSecret(),
		Allowed:      allowed,
		AllowAny:     cfg.AllowAny,
		Settings:     func() any { return cfg.settings(store) },
		Services:     store,
	}
	if sunDevices != nil {
		srv.Sunshine = sunDevices
	}
	// The generic app Moonshine streams to start any game: the web UI warns
	// when Sunshine lacks it, and can add it to apps.json.
	sunApp := &sunshine.Launcher{Name: cfg.SunshineApp, Exe: launchExe(cfg.ExportBinary)}
	if sunFound {
		sunApp.File = sunPaths.Apps
		if c := sunApp.Check(); c.Status != sunshine.AppOK {
			log.Warn("Sunshine has no app running `sunlight launch`: games cannot start until it is added (web UI banner)",
				"app", cfg.SunshineApp, "status", c.Status, "file", c.File, "err", c.Error)
		}
	}
	srv.Launcher = sunApp
	if sunFound {
		restarter, why := sunshine.NewRestarter(cfg.SunshineRestart)
		if restarter != nil {
			log.Info("sunshine restart", "method", restarter.String())
		} else {
			log.Info("sunshine restart not available", "reason", why)
		}
		health := &sunshine.Health{ConfigDir: sunPaths.ConfigDir, ConfigFile: sunPaths.ConfigFile, Restarter: restarter,
			Busy: sunlightBusy(sessions), Events: broker, Log: log}
		go health.Run(ctx, 10*time.Second)
		srv.SunshineHealth = health
	}
	if ring != nil {
		srv.Logs = ring.Lines
	}
	srv.Custom = customs
	if cfg.MCP {
		tokens, err := web.OpenTokens(filepath.Join(cfg.DataDir, "mcp.json"))
		if err != nil {
			return fmt.Errorf("mcp.json: %w", err)
		}
		srv.Tokens = tokens
		srv.MCP = &mcp.Server{
			Backend: mcp.Backend{
				Registry:    registry,
				Sessions:    sessions,
				Custom:      customs,
				Logs:        srv.Logs,
				Settings:    srv.Settings,
				Services:    store,
				SunshineApp: cfg.SunshineApp,
				Prompts:     prompts,
				Sunshine:    srv.SunshineHealth,
				Language:    cfg.Language,
				PublicGame:  api.PublicGame,
				GetReady:    func(ctx context.Context, pid, id string) (any, error) { return srv.GameReady(ctx, pid, id) },
				SetReady: func(ctx context.Context, pid, id string, c *provider.ReadyConfig) (any, error) {
					return srv.SetGameReady(ctx, pid, id, c)
				},
				Info: func() map[string]any {
					return map[string]any{"name": cfg.Name, "version": version.Version, "api_version": version.APIVersion,
						"fingerprint": tlsSrc.Fingerprint(), "tls_source": tlsSrc.Kind(), "sunshine_app": cfg.SunshineApp, "data_dir": cfg.DataDir}
				},
			},
			Name:    "sunlight",
			Version: version.Version,
			Log:     log,
		}
	}
	if cfg.Web {
		wa, err := setupWeb(cfg, log)
		if err != nil {
			return err
		}
		srv.Web = wa
	}

	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	httpSrv := &http.Server{
		Handler:           srv.Handler(),
		TLSConfig:         serverTLS(tlsSrc),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelDebug),
	}

	// Admin API on its own loopback listener; its URL and token go to a
	// file only the service account can read.
	admLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	admSrv := &http.Server{Handler: srv.AdminHandler(), ReadHeaderTimeout: 10 * time.Second}
	adminFile := filepath.Join(cfg.DataDir, "admin.json")
	if err := writeAdminFile(adminFile, "http://"+admLn.Addr().String(), srv.AdminToken); err != nil {
		return err
	}
	defer os.Remove(adminFile)

	// MCP over plain HTTP: most MCP clients cannot pin a self-signed
	// certificate. Tokens only, LAN filter.
	var mcpSrv *http.Server
	var mcpLn net.Listener
	if srv.MCP != nil && cfg.MCPListen != "" {
		mcpLn, err = net.Listen("tcp", cfg.MCPListen)
		if err != nil {
			return fmt.Errorf("--mcp-listen: %w", err)
		}
		srv.MCPHTTPPort = mcpLn.Addr().(*net.TCPAddr).Port
		mcpSrv = &http.Server{Handler: srv.MCPHTTPHandler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute,
			ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelDebug)}
	}

	errc := make(chan error, 3)
	go func() { errc <- httpSrv.ServeTLS(ln, "", "") }()
	go func() { errc <- admSrv.Serve(admLn) }()
	if mcpSrv != nil {
		go func() { errc <- mcpSrv.Serve(mcpLn) }()
		log.Info("MCP over HTTP", "url", fmt.Sprintf("http://%s:%d/mcp", cfg.Name, srv.MCPHTTPPort))
	}
	log.Info("sunlight listening", "version", version.Version, "addr", ln.Addr().String(),
		"fingerprint", tlsSrc.Fingerprint(), "tls_source", tlsSrc.Kind(), "data_dir", cfg.DataDir, "paired_clients", len(authm.Clients()))
	if cfg.Web {
		log.Info("web UI", "url", fmt.Sprintf("https://%s:%d/", cfg.Name, port))
	}

	if cfg.MDNS {
		// The fingerprint in TXT follows the served certificate (Sunshine
		// regenerates its own on a reset): advertise again when it changes.
		var advMu sync.Mutex
		var adv *mdns.Advertiser
		advertise := func(fp string) {
			advMu.Lock()
			defer advMu.Unlock()
			if adv != nil {
				_ = adv.Stop()
				adv = nil
			}
			a, err := mdns.Start(mdns.Service{Instance: cfg.Name, Port: port, TXT: map[string]string{
				"id":          authm.ServerID(),
				"fp":          fp,
				"api":         strconv.Itoa(version.APIVersion),
				"version":     version.Version,
				"providers":   strings.Join(registry.IDs(), ","),
				"sunshine_id": sunshineID,
			}}, log)
			if err != nil {
				log.Warn("mdns disabled", "err", err)
				return
			}
			adv = a
			log.Info("mdns advertising", append([]any{"service", mdns.ServiceType, "port", port}, a.LogAttrs()...)...)
		}
		advertise(tlsSrc.Fingerprint())
		tlsSrc.OnChange(func(fp, _ string) { advertise(fp) })
		defer func() {
			advMu.Lock()
			defer advMu.Unlock()
			if adv != nil {
				_ = adv.Stop()
			}
		}()
	}

	select {
	case <-ctx.Done():
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	admSrv.Shutdown(shutdownCtx)
	if mcpSrv != nil {
		mcpSrv.Shutdown(shutdownCtx)
	}
	// SSE streams never end on their own; close rather than wait.
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		httpSrv.Close()
	}
	return nil
}

type adminFile struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

func writeAdminFile(path, url, token string) error {
	b, _ := json.Marshal(adminFile{URL: url, Token: token})
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// launchExe is the sunlight executable as Sunshine runs it: the exported
// copy when there is one (the sidecar shares it with steam-headless), else
// this executable.
func launchExe(exported string) string {
	if exported != "" {
		return exported
	}
	self, err := os.Executable()
	if err != nil {
		return "sunlight"
	}
	return self
}

// exportBinary copies the running executable to dst (atomically), so the
// steam-headless container can run the same version as the agent.
func exportBinary(dst string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	in, err := os.Open(self)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

// serverTLS requests (never requires) a client certificate: a Moonlight
// client paired with Sunshine presents its own and needs no token, while
// browsers, PIN pairing and tokens work without one. The certificate is not
// verified here: the API compares it byte for byte with Sunshine's list.
func serverTLS(src *tlscert.Source) *tls.Config {
	return &tls.Config{
		GetCertificate: src.GetCertificate,
		ClientAuth:     tls.RequestClientCert,
		MinVersion:     tls.VersionTLS12,
	}
}

// readSunshineID returns Sunshine's unique id (sunshine_state.json
// root.uniqueid), so Moonshine can tie this companion to a paired host.
func readSunshineID(path, steamRoot string) string {
	candidates := []string{path}
	if path == "" {
		candidates = sunshineStateCandidates(steamRoot)
	}
	for _, p := range candidates {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var st struct {
			Root struct {
				UniqueID string `json:"uniqueid"`
			} `json:"root"`
		}
		if json.Unmarshal(b, &st) == nil && st.Root.UniqueID != "" {
			return st.Root.UniqueID
		}
	}
	return ""
}

func sunshineStateCandidates(steamRoot string) []string {
	var out []string
	for _, d := range sunshine.ConfigDirs(steamRoot) {
		out = append(out, filepath.Join(d, "sunshine_state.json"))
	}
	return out
}

// setupWeb opens the web UI password store. --web-password wins; without a
// password, one is generated on the first start and logged once.
func setupWeb(cfg serveConfig, log *slog.Logger) (*web.Auth, error) {
	wa, err := web.Open(filepath.Join(cfg.DataDir, "web.json"))
	if err != nil {
		return nil, fmt.Errorf("web.json: %w", err)
	}
	switch {
	case cfg.WebPassword != "":
		if !wa.Matches(cfg.WebPassword) {
			if err := wa.SetPassword(cfg.WebPassword); err != nil {
				return nil, fmt.Errorf("--web-password: %w", err)
			}
		}
	case !wa.HasPassword():
		pw := web.GeneratePassword()
		if err := wa.SetPassword(pw); err != nil {
			return nil, err
		}
		log.Warn("web UI password generated, shown only this once (change it in the web UI or with `sunlight web reset-password`)",
			"password", pw)
	}
	return wa, nil
}

// detectSteam returns the Steam root to use, or "" to run without the Steam
// provider: when it is disabled, or when no installation is found and no
// --steam-root was given (an explicit --steam-root that is not a Steam root
// is an error).
func detectSteam(enabled bool, root string) (string, error) {
	if !enabled {
		return "", nil
	}
	found, err := steam.FindRoot(root)
	if err != nil {
		if root == "" && errors.Is(err, steam.ErrSteamNotFound) {
			return "", nil
		}
		return "", err
	}
	return found, nil
}

// newShortcuts builds the "system" provider; Steam Big Picture is listed
// only with the Steam provider (st nil: no Steam).
func newShortcuts(language string, st *steam.Provider) *shortcuts.Provider {
	cfg := shortcuts.Config{Language: language}
	if st != nil {
		cfg.SteamCmd = st.ClientCmd()
	}
	return shortcuts.New(cfg)
}

// openURI is the launcher's Open, or an error without Steam.
func openURI(l steam.Launcher) func(context.Context, string) error {
	if l == nil {
		return func(context.Context, string) error { return errors.New("steam is not available") }
	}
	return l.Open
}

// ackTimeout maps --steam-ack-timeout to steam.Config.AckTimeout, where 0
// means the default and a negative value disables the check.
func ackTimeout(d time.Duration) time.Duration {
	if d <= 0 {
		return -1
	}
	return d
}
