package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
	"github.com/NicolasGuilloux/sunlight/internal/session"
)

// sharedControlSocket is where the steam-headless sidecar setup exposes the
// control socket (volume shared with steam-headless).
const sharedControlSocket = "/run/sunlight/control.sock"

// defaultControlSocket: the shared volume when it exists (inside
// steam-headless, Sunshine's environment has no SUNLIGHT_* variable), else
// the server's default location.
func defaultControlSocket() string {
	if _, err := os.Stat(sharedControlSocket); err == nil {
		return sharedControlSocket
	}
	return filepath.Join(defaultDataDir(), "control.sock")
}

func parseTarget(f envFlags, cmd string) (string, string, error) {
	switch f.NArg() {
	case 0:
		return "", "", nil
	case 2:
		return f.Arg(0), f.Arg(1), nil
	}
	return "", "", fmt.Errorf("usage: sunlight %s [<provider> <id>]", cmd)
}

// runLaunch is the command of a Sunshine app. It starts the game (the one
// given, or the one Moonshine queued with POST /v1/games/{provider}/{id}/launch),
// stays alive while it runs, and stops it when Sunshine terminates it.
func runLaunch(args []string) error {
	var socket, logLevel string
	f := newFlags("launch")
	f.String(&socket, "control-socket", defaultControlSocket(), "control socket of the sunlight server")
	f.String(&logLevel, "log-level", "info", "debug, info, warn or error")
	if err := f.Parse(args); err != nil {
		return err
	}
	providerID, id, err := parseTarget(f, "launch")
	if err != nil {
		return err
	}
	log := newLogger(logLevel)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	c := session.Client{Socket: socket, Log: log}
	res, err := c.Launch(ctx, providerID, id, provider.CurrentSunshineVars(), &session.Runner{Log: log})
	if err != nil {
		return err
	}
	log.Info("session over", "reason", res.Reason, "exit_code", res.ExitCode)
	return nil
}

// runStop stops a game started by `sunlight launch` (Sunshine "undo"
// command, or by hand). Nothing running is not an error.
func runStop(args []string) error {
	var socket, logLevel string
	f := newFlags("stop")
	f.String(&socket, "control-socket", defaultControlSocket(), "control socket of the sunlight server")
	f.String(&logLevel, "log-level", "info", "debug, info, warn or error")
	if err := f.Parse(args); err != nil {
		return err
	}
	providerID, id, err := parseTarget(f, "stop")
	if err != nil {
		return err
	}
	log := newLogger(logLevel)
	c := session.Client{Socket: socket, Log: log}
	n, err := c.Stop(context.Background(), providerID, id, &session.Runner{Log: log})
	if errors.Is(err, session.ErrNotRunning) {
		fmt.Println("no game running")
		return nil
	}
	if err != nil {
		return err
	}
	fmt.Printf("stopped %d game(s)\n", n)
	return nil
}
