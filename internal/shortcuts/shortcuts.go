// Package shortcuts is the built-in "system" provider: things to stream
// that are not games, launched and stopped like games.
//
//   - desktop: the desktop itself. Nothing is started; the session lasts
//     until the stream ends or a stop.
//   - steam-bigpicture: Steam Big Picture, opened with
//     `steam steam://open/bigpicture` and closed with
//     `steam steam://close/bigpicture` at the end (Steam keeps running).
//     Listed only when the Steam provider is enabled.
//
// Shortcuts have kind "shortcut": /v1/games leaves them out unless asked
// (?kind=shortcut or ?kind=all), and they do not count in play statistics.
package shortcuts

import (
	"context"
	"fmt"
	"strings"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
	"github.com/NicolasGuilloux/sunlight/internal/steam"
)

// ProviderID is the id of the built-in provider.
const ProviderID = "system"

// Shortcut ids.
const (
	Desktop    = "desktop"
	BigPicture = "steam-bigpicture"
)

// BigPictureWindowTitle is the title of Steam's Big Picture window (Linux
// and Windows): the session is ready once that window fills the display.
const BigPictureWindowTitle = "Steam Big Picture Mode"

// Config sets up the provider.
type Config struct {
	// Language is the server's default language (ISO 639-1): the desktop is
	// "Bureau" in French, "Desktop" otherwise.
	Language string
	// SteamCmd is the Steam client command written in launch plans (the
	// Steam provider's, steam.exe on Windows). Empty: no Big Picture.
	SteamCmd string
}

// Provider lists the shortcuts.
type Provider struct{ cfg Config }

// New builds the provider.
func New(cfg Config) *Provider { return &Provider{cfg: cfg} }

func (p *Provider) ID() string   { return ProviderID }
func (p *Provider) Name() string { return "System" }

// Plain: shortcuts get no shared artwork or metadata (a search for
// "Desktop" only finds unrelated games).
func (p *Provider) Plain() bool { return true }

func (p *Provider) desktopName() string {
	if strings.HasPrefix(strings.ToLower(p.cfg.Language), "fr") {
		return "Bureau"
	}
	return "Desktop"
}

func (p *Provider) list() []provider.Game {
	out := []provider.Game{p.shortcut(Desktop, p.desktopName())}
	if p.cfg.SteamCmd != "" {
		out = append(out, p.shortcut(BigPicture, "Steam Big Picture"))
	}
	return out
}

func (p *Provider) shortcut(id, name string) provider.Game {
	return provider.Game{
		Provider:  ProviderID,
		ID:        id,
		Name:      name,
		Kind:      provider.KindShortcut,
		Installed: true,
		Owned:     true,
		State:     provider.StateInstalled,
	}
}

// Games lists the shortcuts.
func (p *Provider) Games(context.Context, provider.ListOptions) ([]provider.Game, error) {
	return p.list(), nil
}

// Game returns one shortcut.
func (p *Provider) Game(_ context.Context, id string) (provider.Game, error) {
	for _, g := range p.list() {
		if g.ID == id {
			return g, nil
		}
	}
	return provider.Game{}, fmt.Errorf("%w: shortcut %q", provider.ErrNotFound, id)
}

// Status is shown by /v1/system.
func (p *Provider) Status(context.Context) any {
	ids := []string{}
	for _, g := range p.list() {
		ids = append(ids, g.ID)
	}
	return map[string]any{"shortcuts": ids}
}

// LaunchPlan holds the session open (WatchHold). Big Picture is opened
// through the Steam client command, detached so that a `steam` that becomes
// the client is never killed, and closed again when the session ends.
func (p *Provider) LaunchPlan(ctx context.Context, id string, _ provider.SunshineEnv) (provider.LaunchPlan, error) {
	g, err := p.Game(ctx, id)
	if err != nil {
		return provider.LaunchPlan{}, err
	}
	plan := provider.LaunchPlan{
		Provider: ProviderID,
		GameID:   g.ID,
		Name:     g.Name,
		Watch:    provider.Watch{Kind: provider.WatchHold},
	}
	if id == Desktop {
		plan.Ready.Immediate = true // the stream shows the desktop already
	}
	if id == BigPicture {
		plan.Command = []string{p.cfg.SteamCmd, steam.OpenBigPictureURI}
		plan.StopCommand = []string{p.cfg.SteamCmd, steam.CloseBigPictureURI}
		plan.Detach = true
		plan.Watch.CloseURI = steam.CloseBigPictureURI
		plan.Ready.Probes = []provider.ReadyProbe{{Type: provider.ProbeFullscreen, Owner: "any",
			Title: "(?i)^" + BigPictureWindowTitle + "$"}}
	}
	return plan, nil
}

// ReadyDefault implements provider.ReadyDefaults.
func (p *Provider) ReadyDefault(ctx context.Context, id string) (provider.ReadyConfig, error) {
	plan, err := p.LaunchPlan(ctx, id, provider.SunshineEnv{})
	return plan.Ready, err
}

// StopOrphan ends a held shortcut whose runner is gone (session manager
// LocalStop): its CloseURI is opened through open, the server's Steam
// launcher (exec or agent), which reaches the client also when the server
// runs outside its session. handled is false for any other plan; found is
// true when the session can end (the desktop has nothing to close).
func StopOrphan(ctx context.Context, plan provider.LaunchPlan, open func(context.Context, string) error) (handled, found bool, err error) {
	if plan.Watch.Kind != provider.WatchHold {
		return false, false, nil
	}
	if plan.Watch.CloseURI == "" {
		return true, true, nil // the desktop: nothing to close
	}
	if err := open(ctx, plan.Watch.CloseURI); err != nil {
		return true, false, err
	}
	return true, true, nil
}
