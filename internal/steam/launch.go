package steam

import (
	"context"
	"path/filepath"
	"strconv"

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
	return provider.LaunchPlan{
		Provider: ProviderID,
		GameID:   appStr,
		Name:     a.Manifest.Name,
		Command:  cmd,
		// `steam` becomes the client when none is running: never tie it to
		// the runner's lifetime.
		Detach: true,
		Watch: provider.Watch{
			Kind:         provider.WatchSteam,
			SteamAppID:   appid,
			InstallDir:   installDir,
			StartTimeout: provider.Seconds(s.cfg.StartTimeout.Seconds()),
		},
	}, nil
}
