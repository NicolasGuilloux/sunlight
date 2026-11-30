package steam

import (
	"context"
	"path/filepath"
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
// setting; Steam has no generic switch for it.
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
	cmd := []string{s.cfg.ClientCmd}
	args := provider.ExpandArgs(s.cfg.LaunchArgs, env, map[string]string{"appid": appStr})
	if len(args) == 0 {
		cmd = append(cmd, "steam://rungameid/"+appStr)
	} else {
		cmd = append(append(cmd, "-applaunch", appStr), args...)
	}
	installDir := ""
	if a.Manifest.InstallDir != "" {
		installDir = filepath.Join(a.Manifest.Library, "steamapps", "common", a.Manifest.InstallDir)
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
		Detach: true,
		Watch:  watch,
	}, nil
}

const (
	defaultAckTimeout = 25 * time.Second
	// ackSettle: a client younger than this may still be logging in or
	// updating, and take long to read the command: no check then.
	ackSettle = 90 * time.Second
)

// ackWatch asks the runner to check that the client takes the command
// (Watch.AckLog), when the client runs and settled. A client that stopped
// handling commands (seen on Mewenn: logged off after an interrupted
// `steam -shutdown`, process still alive) then fails the launch in
// AckTimeout instead of the silent StartTimeout wait.
func (s *Provider) ackWatch(w *provider.Watch) {
	if s.cfg.AckTimeout <= 0 {
		return
	}
	since := clientSince(s.cfg.Root)
	if since.IsZero() || time.Since(since) < ackSettle {
		return
	}
	logs := filepath.Join(s.cfg.Root, "logs")
	w.AckLog = filepath.Join(logs, "console_log.txt")
	w.ConnectionLog = filepath.Join(logs, "connection_log.txt")
	w.AckTimeout = provider.Seconds(s.cfg.AckTimeout.Seconds())
	if w.AckTimeout <= 0 {
		w.AckTimeout = 1
	}
}
