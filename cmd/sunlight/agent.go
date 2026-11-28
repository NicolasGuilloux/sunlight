package main

import (
	"context"
	"errors"
	"flag"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/agent"
	"github.com/NicolasGuilloux/sunlight/internal/service"
	"github.com/NicolasGuilloux/sunlight/internal/steam"
)

var flagHelp = flag.ErrHelp

// runAgent runs next to the Steam client (inside steam-headless) and opens
// steam://install|uninstall URIs on behalf of a sidecar Sunlight.
func runAgent(args []string) error {
	var socket, steamCmd, confirmCmd, logLevel string
	var confirmDelay time.Duration
	f := newFlags("agent")
	f.String(&socket, "agent-socket", "/run/sunlight/agent.sock", "Unix socket to listen on (in a volume shared with the sidecar)")
	f.String(&steamCmd, "steam-cmd", "steam", "Steam client command")
	f.String(&confirmCmd, "confirm-cmd", "", "shell command run after install/uninstall to accept the client dialog")
	f.Duration(&confirmDelay, "confirm-delay", 3*time.Second, "delay before --confirm-cmd")
	f.String(&logLevel, "log-level", "info", "debug, info, warn or error")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flagHelp) {
			return nil
		}
		return err
	}
	log := newLogger(logLevel)
	l, err := steam.NewLauncher(steam.LauncherConfig{
		Mode:         steam.ModeExec,
		SteamCmd:     steamCmd,
		ConfirmCmd:   confirmCmd,
		ConfirmDelay: confirmDelay,
		Log:          log,
	})
	if err != nil {
		return err
	}
	srv := &agent.Server{Socket: socket, Open: l.Open, Allow: steam.ValidateURI, Log: log}
	return service.Run("SunlightAgent", func(ctx context.Context) error { return srv.ListenAndServe(ctx) })
}
