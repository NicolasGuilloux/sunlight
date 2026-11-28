// Command sunlight is the Moonshine companion service.
//
//	sunlight [serve] [flags]        run the service (default)
//	sunlight agent [flags]          run the steam:// helper next to the Steam client
//	sunlight pair list|approve|deny pairing requests (local admin)
//	sunlight clients list|revoke    paired devices (local admin)
//	sunlight version
//
// Every flag can also be set with an environment variable, e.g.
// --steam-api-key / SUNLIGHT_STEAM_API_KEY.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/NicolasGuilloux/sunlight/internal/version"
)

const usage = `Sunlight %s - Moonshine companion service

Usage:
  sunlight [serve] [flags]            run the service (default)
  sunlight agent [flags]              run the steam:// helper next to the Steam client
  sunlight pair list                  list pending pairing requests
  sunlight pair approve <PIN> [id]    approve the device showing this PIN
  sunlight pair deny <id>             reject a pairing request
  sunlight clients list               list paired devices
  sunlight clients revoke <id>        revoke a device
  sunlight version

Run "sunlight <command> -h" for the flags of a command.
`

func main() {
	args := os.Args[1:]
	cmd := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	var err error
	switch cmd {
	case "serve":
		err = runServe(args)
	case "agent":
		err = runAgent(args)
	case "pair":
		err = runPair(args)
	case "clients":
		err = runClients(args)
	case "version":
		fmt.Println("sunlight", version.Version)
	case "help", "-h", "--help":
		fmt.Printf(usage, version.Version)
	default:
		fmt.Fprintf(os.Stderr, usage, version.Version)
		err = fmt.Errorf("unknown command %q", cmd)
	}
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "sunlight:", err)
		os.Exit(1)
	}
}
