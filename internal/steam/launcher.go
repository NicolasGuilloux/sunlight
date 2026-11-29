package steam

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/agent"
)

// Launcher delivers steam:// URIs to the running Steam client.
type Launcher interface {
	Open(ctx context.Context, uri string) error
	Name() string
}

// Launcher modes.
const (
	ModeAuto  = "auto"  // pick the first available method at each call
	ModeExec  = "exec"  // run `steam <uri>` (steam.exe on Windows)
	ModePipe  = "pipe"  // write to ~/.steam/steam.pipe (Linux, experimental)
	ModeAgent = "agent" // ask `sunlight agent` over a Unix socket
)

// LauncherConfig configures NewLauncher.
type LauncherConfig struct {
	Mode        string
	Root        string // Steam root
	SteamCmd    string // exec mode: client command, default "steam" / registry SteamExe
	Pipe        string // pipe mode: default ~/.steam/steam.pipe
	AgentSocket string // agent mode
	// ConfirmCmd, if set, runs through the shell ConfirmDelay after an
	// install/uninstall URI was delivered, with SUNLIGHT_STEAM_URI,
	// SUNLIGHT_ACTION and SUNLIGHT_APPID in its environment. Use it to
	// accept the client's install dialog (e.g. with xdotool).
	ConfirmCmd   string
	ConfirmDelay time.Duration
	Log          *slog.Logger
}

var (
	allowedURI    = regexp.MustCompile(`^steam://(install|uninstall)/([0-9]{1,10})$`)
	bigPictureURI = regexp.MustCompile(`^steam://(open|close)/bigpicture$`)
)

// ValidateURI restricts what Sunlight (and the agent) will ever open:
// install and uninstall of an app, opening and closing Big Picture.
func ValidateURI(uri string) error {
	if !allowedURI.MatchString(uri) && !bigPictureURI.MatchString(uri) {
		return fmt.Errorf("steam uri not allowed: %q", uri)
	}
	return nil
}

// InstallURI and UninstallURI build the client commands.
func InstallURI(appid uint32) string   { return fmt.Sprintf("steam://install/%d", appid) }
func UninstallURI(appid uint32) string { return fmt.Sprintf("steam://uninstall/%d", appid) }

// Big Picture URIs (the steam-bigpicture shortcut).
const (
	OpenBigPictureURI  = "steam://open/bigpicture"
	CloseBigPictureURI = "steam://close/bigpicture"
)

// NewLauncher builds the launcher for cfg.Mode.
func NewLauncher(cfg LauncherConfig) (Launcher, error) {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.ConfirmDelay == 0 {
		cfg.ConfirmDelay = 3 * time.Second
	}
	var l Launcher
	switch cfg.Mode {
	case "", ModeAuto:
		l = &autoLauncher{cfg: cfg}
	case ModeExec:
		l = newExecLauncher(cfg)
	case ModePipe:
		p, err := newPipeLauncher(cfg)
		if err != nil {
			return nil, err
		}
		l = p
	case ModeAgent:
		if cfg.AgentSocket == "" {
			return nil, errors.New("agent mode needs an agent socket path")
		}
		// The agent applies its own confirm command, next to the client.
		return &agentLauncher{c: agent.Client{Socket: cfg.AgentSocket}}, nil
	default:
		return nil, fmt.Errorf("unknown launcher mode %q (auto, exec, pipe, agent)", cfg.Mode)
	}
	return withConfirm(l, cfg), nil
}

// ---------------------------------------------------------------------------

type execLauncher struct {
	argv []string
	log  *slog.Logger
}

func (e *execLauncher) Name() string { return "exec:" + e.argv[0] }

// Open starts the client command without waiting for it: when Steam already
// runs, the command forwards the URI and exits; when it does not, the command
// becomes the client itself, which must not be tied to our lifetime.
func (e *execLauncher) Open(ctx context.Context, uri string) error {
	if err := ValidateURI(uri); err != nil {
		return err
	}
	args := append(append([]string{}, e.argv[1:]...), uri)
	cmd := exec.Command(e.argv[0], args...)
	cmd.Env = os.Environ()
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("run %s: %w", e.argv[0], err)
	}
	go func() {
		if err := cmd.Wait(); err != nil {
			e.log.Debug("steam command exited", "uri", uri, "err", err)
		}
	}()
	return nil
}

type agentLauncher struct{ c agent.Client }

func (a *agentLauncher) Name() string { return "agent:" + a.c.Socket }
func (a *agentLauncher) Open(ctx context.Context, uri string) error {
	if err := ValidateURI(uri); err != nil {
		return err
	}
	return a.c.Open(ctx, uri)
}

// autoLauncher re-evaluates the available methods at every call, since the
// agent socket or the Steam pipe may appear after Sunlight started.
type autoLauncher struct {
	cfg  LauncherConfig
	mu   sync.Mutex
	last string
}

func (a *autoLauncher) Name() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.last == "" {
		return "auto"
	}
	return "auto(" + a.last + ")"
}

func (a *autoLauncher) pick() (Launcher, error) {
	if a.cfg.AgentSocket != "" {
		if fi, err := os.Stat(a.cfg.AgentSocket); err == nil && fi.Mode()&os.ModeSocket != 0 {
			return &agentLauncher{c: agent.Client{Socket: a.cfg.AgentSocket}}, nil
		}
	}
	if e := newExecLauncher(a.cfg); e.available() {
		return e, nil
	}
	if p, err := newPipeLauncher(a.cfg); err == nil && p.available() {
		return p, nil
	}
	return nil, fmt.Errorf("%w: no agent socket, no steam command and no steam.pipe found", ErrNoLauncher)
}

func (a *autoLauncher) Open(ctx context.Context, uri string) error {
	l, err := a.pick()
	if err != nil {
		return err
	}
	a.mu.Lock()
	a.last = l.Name()
	a.mu.Unlock()
	return l.Open(ctx, uri)
}

// ErrNoLauncher means the Steam client cannot be reached.
var ErrNoLauncher = errors.New("cannot reach the Steam client")

// ---------------------------------------------------------------------------

type confirmLauncher struct {
	Launcher
	cfg LauncherConfig
}

func withConfirm(l Launcher, cfg LauncherConfig) Launcher {
	if strings.TrimSpace(cfg.ConfirmCmd) == "" {
		return l
	}
	return &confirmLauncher{Launcher: l, cfg: cfg}
}

func (c *confirmLauncher) Open(ctx context.Context, uri string) error {
	if err := c.Launcher.Open(ctx, uri); err != nil {
		return err
	}
	// Agent deliveries are confirmed by the agent itself.
	if _, isAgent := c.Launcher.(*agentLauncher); isAgent {
		return nil
	}
	if strings.HasPrefix(c.Launcher.Name(), "auto(agent:") {
		return nil
	}
	// Only install and uninstall open a dialog to confirm.
	m := allowedURI.FindStringSubmatch(uri)
	if m == nil {
		return nil
	}
	go func() {
		time.Sleep(c.cfg.ConfirmDelay)
		cmd := shellCommand(c.cfg.ConfirmCmd)
		cmd.Env = append(os.Environ(), "SUNLIGHT_STEAM_URI="+uri, "SUNLIGHT_ACTION="+m[1], "SUNLIGHT_APPID="+m[2])
		out, err := cmd.CombinedOutput()
		if err != nil {
			c.cfg.Log.Warn("confirm command failed", "uri", uri, "err", err, "output", strings.TrimSpace(string(out)))
			return
		}
		c.cfg.Log.Info("confirm command ran", "uri", uri)
	}()
	return nil
}
