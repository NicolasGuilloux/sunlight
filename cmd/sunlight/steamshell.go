package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/session"
	"github.com/NicolasGuilloux/sunlight/internal/steam"
)

// runSteamLaunchShell is the shell the Linux Steam client runs its game
// launch commands with, when it was started with STEAM_GAME_LAUNCH_SHELL
// set to a script running `sunlight steam-launch-shell "$@"`: the client
// then runs `$STEAM_GAME_LAUNCH_SHELL "<command>"` where it otherwise runs
// `/bin/sh -c "<command>"`. A game that Sunlight launched with a wrapper
// (--steam-gamescope) runs inside it; any other launch, or any failure to
// get or find the wrapper, runs as with /bin/sh -c.
func runSteamLaunchShell(args []string) error {
	if len(args) > 0 && args[0] == "-c" {
		args = args[1:]
	}
	if len(args) == 0 {
		return errors.New("usage: sunlight steam-launch-shell <command>")
	}
	wrapper := steamWrapper(os.Getenv("SteamAppId"))
	if len(wrapper) > 0 {
		path, err := exec.LookPath(wrapper[0])
		if err != nil {
			fmt.Fprintf(os.Stderr, "sunlight: %v: the game runs without %s\n", err, wrapper[0])
			wrapper = nil
		} else {
			wrapper[0] = path
			fmt.Fprintf(os.Stderr, "sunlight: the game runs in %s\n", strings.Join(wrapper, " "))
		}
	}
	argv := launchShellArgv(wrapper, args)
	env := os.Environ()
	if len(wrapper) > 0 {
		env = withRuntimeDir(env)
	}
	return syscall.Exec(argv[0], argv, env)
}

// launchShellArgv: /bin/sh -c <command> [args...], inside the wrapper when
// there is one.
func launchShellArgv(wrapper, args []string) []string {
	argv := append([]string{"/bin/sh", "-c"}, args...)
	if len(wrapper) == 0 {
		return argv
	}
	return append(append(append([]string{}, wrapper...), "--"), argv...)
}

// steamWrapper asks the server for the wrapper of the Steam game appid,
// within a few seconds: the game must start anyway.
func steamWrapper(appid string) []string {
	if appid == "" {
		return nil
	}
	socket := os.Getenv(envName("control-socket"))
	if socket == "" {
		socket = defaultControlSocket()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	w, err := session.Client{Socket: socket}.Wrapper(ctx, steam.ProviderID, appid)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sunlight: %v\n", err)
	}
	return w
}

// withRuntimeDir gives the wrapper a usable XDG_RUNTIME_DIR, where
// gamescope creates its Wayland socket. In steam-headless the variable
// names a folder that does not exist inside the Steam client's own
// namespace; a private folder replaces it then (left behind: exec does
// not return).
func withRuntimeDir(env []string) []string {
	dir := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "XDG_RUNTIME_DIR="); ok {
			dir = v
		}
	}
	if dir != "" {
		if f, err := os.CreateTemp(dir, ".sunlight-*"); err == nil {
			f.Close()
			os.Remove(f.Name())
			return env
		}
	}
	tmp, err := os.MkdirTemp("", "sunlight-runtime-")
	if err != nil {
		return env
	}
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, "XDG_RUNTIME_DIR=") {
			out = append(out, kv)
		}
	}
	return append(out, "XDG_RUNTIME_DIR="+tmp)
}
