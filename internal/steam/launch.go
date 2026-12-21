package steam

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// LaunchPlan implements provider.Launcher.
//
// Without launch arguments the plan runs `steam steam://rungameid/<appid>`,
// the documented way to start a game through a running client. With
// arguments (Config.LaunchArgs) it runs `steam -applaunch <appid> <args>`,
// which passes them to the game after the user's own launch options.
//
// Steam starts the game itself, so the game does not inherit the runner's
// environment: the Sunshine stream parameters can only reach it through the
// launch arguments. Whether a game starts fullscreen is the game's own
// setting; Steam has no generic switch for it. Some engines have a
// resolution switch over the one their games saved: a game of one of
// Config.ResolutionEngines (DetectEngine) gets the stream's.
func (s *Provider) LaunchPlan(ctx context.Context, id string, env provider.SunshineEnv) (provider.LaunchPlan, error) {
	appid, err := parseAppID(id)
	if err != nil {
		return provider.LaunchPlan{}, err
	}
	s.ensureScanned()
	a, ok := s.tracker.Apps()[appid]
	if !ok || !a.Manifest.Installed() {
		return provider.LaunchPlan{}, provider.ErrNotInstalled
	}
	if a.Download != nil && a.State != provider.StateUpdateRequired {
		return provider.LaunchPlan{}, provider.ErrBusy
	}
	appStr := strconv.FormatUint(uint64(appid), 10)
	installDir := ""
	if a.Manifest.InstallDir != "" {
		installDir = filepath.Join(a.Manifest.Library, "steamapps", "common", a.Manifest.InstallDir)
	}
	cmd := []string{s.cfg.ClientCmd}
	args := provider.ExpandArgs(s.cfg.LaunchArgs, env, map[string]string{"appid": appStr})
	if len(s.cfg.ResolutionEngines) > 0 && env.Width > 0 && env.Height > 0 {
		if e := DetectEngine(installDir); slices.Contains(s.cfg.ResolutionEngines, e) {
			if res := resolutionArgs(e, env, args); res != nil {
				s.cfg.Log.Info("launching at the stream resolution", "appid", appid, "engine", e, "width", env.Width, "height", env.Height)
				args = append(args, res...)
			}
		}
	}
	if len(args) == 0 {
		cmd = append(cmd, "steam://rungameid/"+appStr)
	} else {
		cmd = append(append(cmd, "-applaunch", appStr), args...)
	}
	var wrapper []string
	if s.cfg.Gamescope != "" && env.Width > 0 && env.Height > 0 {
		wrapper = provider.ExpandArgs(s.cfg.Gamescope, env, map[string]string{"appid": appStr})
		if shell, known := clientLaunchShell(); known && shell == "" {
			s.cfg.Log.Warn("gamescope: the Steam client was started without STEAM_GAME_LAUNCH_SHELL, the game runs without gamescope", "appid", appid)
		} else {
			s.cfg.Log.Info("launching in gamescope", "appid", appid, "command", wrapper)
		}
	}
	watch := provider.Watch{
		Kind:         provider.WatchSteam,
		SteamAppID:   appid,
		InstallDir:   installDir,
		StartTimeout: provider.Seconds(s.cfg.StartTimeout.Seconds()),
	}
	s.ackWatch(&watch)
	return provider.LaunchPlan{
		Provider: ProviderID,
		GameID:   appStr,
		Name:     a.Manifest.Name,
		Command:  cmd,
		// `steam` becomes the client when none is running: never tie it to
		// the runner's lifetime.
		Detach:  true,
		Wrapper: wrapper,
		Watch:   watch,
	}, nil
}

const (
	defaultAckTimeout = 25 * time.Second
	// ackSettle: a client younger than this may still be logging in or
	// updating, and take long to read the command: it gets ackSettle to
	// take it instead of AckTimeout.
	ackSettle = 90 * time.Second
)

// ackWatch asks the runner to follow the client's console log
// (Watch.AckLog) when the client runs. A client that stopped handling
// commands (seen on Mewenn: logged off after an interrupted
// `steam -shutdown`, process still alive) then fails the launch in
// AckTimeout (ackSettle for a client that just started) instead of the
// silent StartTimeout wait; a launch waiting for an answer on the PC (the
// game's EULA) is reported as the session's attention, and sent again
// once the user accepted the EULA (Watch.EulaConfig).
func (s *Provider) ackWatch(w *provider.Watch) {
	if s.cfg.AckTimeout <= 0 {
		return
	}
	since := clientSince(s.cfg.Root)
	if since.IsZero() {
		return
	}
	ack := s.cfg.AckTimeout
	if time.Since(since) < ackSettle {
		ack = max(ack, ackSettle)
	}
	logs := filepath.Join(s.cfg.Root, "logs")
	w.AckLog = filepath.Join(logs, "console_log.txt")
	w.ConnectionLog = filepath.Join(logs, "connection_log.txt")
	w.AckTimeout = max(provider.Seconds(ack.Seconds()), 1)
	if u, err := CurrentUser(s.cfg.Root, s.cfg.SteamID64); err == nil {
		w.EulaConfig = filepath.Join(s.cfg.Root, "userdata", u.AccountID(), "config", "localconfig.vdf")
	}
}
