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
	"strconv"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/api"
	"github.com/NicolasGuilloux/sunlight/internal/auth"
	"github.com/NicolasGuilloux/sunlight/internal/catalog"
	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/mdns"
	"github.com/NicolasGuilloux/sunlight/internal/service"
	"github.com/NicolasGuilloux/sunlight/internal/steam"
	"github.com/NicolasGuilloux/sunlight/internal/tlscert"
	"github.com/NicolasGuilloux/sunlight/internal/version"
)

// DefaultPort stays clear of Sunshine's ports (47984-48010).
const DefaultPort = 47900

type serveConfig struct {
	Listen        string
	DataDir       string
	Name          string
	LogLevel      string
	SteamRoot     string
	SteamAPIKey   string
	SteamID       string
	PathMap       string
	Launcher      string
	SteamCmd      string
	SteamPipe     string
	AgentSocket   string
	ConfirmCmd    string
	ConfirmDelay  time.Duration
	AllowCIDR     string
	AllowAny      bool
	MDNS          bool
	SunshineState string
	ExportBinary  string
}

func parseServe(args []string) (serveConfig, error) {
	var c serveConfig
	f := newFlags("serve")
	host, _ := os.Hostname()
	f.String(&c.Listen, "listen", fmt.Sprintf(":%d", DefaultPort), "HTTPS listen address")
	f.String(&c.DataDir, "data-dir", defaultDataDir(), "directory for the certificate, tokens and admin file")
	f.String(&c.Name, "name", host, "name shown to Moonshine")
	f.String(&c.LogLevel, "log-level", "info", "debug, info, warn or error")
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
	f.String(&c.SunshineState, "sunshine-state", "", "path to sunshine_state.json, to advertise the Sunshine unique id")
	f.String(&c.ExportBinary, "export-binary", "", "copy this executable to a path at startup (to run `sunlight agent` from a shared volume)")
	if err := f.Parse(args); err != nil {
		return c, err
	}
	return c, readKey()
}

func runServe(args []string) error {
	cfg, err := parseServe(args)
	if err != nil {
		if errors.Is(err, flagHelp) {
			return nil
		}
		return err
	}
	log := newLogger(cfg.LogLevel)
	return service.Run("Sunlight", func(ctx context.Context) error { return serve(ctx, cfg, log) })
}

func serve(ctx context.Context, cfg serveConfig, log *slog.Logger) error {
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
	launcher, err := steam.NewLauncher(steam.LauncherConfig{
		Mode:         cfg.Launcher,
		Root:         cfg.SteamRoot,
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
	st, err := steam.New(steam.Config{
		Root:      cfg.SteamRoot,
		PathMap:   pm,
		WebAPIKey: cfg.SteamAPIKey,
		SteamID64: cfg.SteamID,
		Launcher:  launcher,
		Events:    broker,
		Log:       log,
	})
	if err != nil {
		return err
	}
	log.Info("steam found", "root", st.Root(), "launcher", launcher.Name(), "web_api", cfg.SteamAPIKey != "")
	go st.Run(ctx)

	authm, err := auth.Open(filepath.Join(cfg.DataDir, "state.json"))
	if err != nil {
		return err
	}
	cert, err := tlscert.LoadOrCreate(cfg.DataDir, cfg.Name)
	if err != nil {
		return err
	}
	fp := tlscert.Fingerprint(cert)
	sunshineID := readSunshineID(cfg.SunshineState, st.Root())

	srv := &api.Server{
		Stores:     []catalog.Store{st},
		Auth:       authm,
		Events:     broker,
		Log:        log,
		Info:       api.Info{Name: cfg.Name, ID: authm.ServerID(), Fingerprint: fp, SunshineID: sunshineID},
		AdminToken: auth.NewSecret(),
		Allowed:    allowed,
		AllowAny:   cfg.AllowAny,
	}

	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	httpSrv := &http.Server{
		Handler:           srv.Handler(),
		TLSConfig:         &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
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

	errc := make(chan error, 2)
	go func() { errc <- httpSrv.ServeTLS(ln, "", "") }()
	go func() { errc <- admSrv.Serve(admLn) }()
	log.Info("sunlight listening", "version", version.Version, "addr", ln.Addr().String(),
		"fingerprint", fp, "data_dir", cfg.DataDir, "paired_clients", len(authm.Clients()))

	if cfg.MDNS {
		adv, err := mdns.Start(mdns.Service{Instance: cfg.Name, Port: port, TXT: map[string]string{
			"id":          authm.ServerID(),
			"fp":          fp,
			"api":         strconv.Itoa(version.APIVersion),
			"version":     version.Version,
			"stores":      "steam",
			"sunshine_id": sunshineID,
		}})
		if err != nil {
			log.Warn("mdns disabled", "err", err)
		} else {
			defer adv.Stop()
			log.Info("mdns advertising", "service", mdns.ServiceType, "port", port)
		}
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
	if h, err := os.UserHomeDir(); err == nil {
		out = append(out, filepath.Join(h, ".config", "sunshine", "sunshine_state.json"))
	}
	// Steam root is usually <home>/.local/share/Steam or <home>/.steam/steam.
	for _, up := range []string{"../../..", "../.."} {
		out = append(out, filepath.Join(steamRoot, up, ".config", "sunshine", "sunshine_state.json"))
	}
	out = append(out,
		"/home/default/.config/sunshine/sunshine_state.json",
		`C:\Program Files\Sunshine\config\sunshine_state.json`,
	)
	return out
}
