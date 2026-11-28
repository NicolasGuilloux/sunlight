// Package version holds build information injected with -ldflags.
package version

// Version is the Sunlight version, overridden at build time:
//
//	go build -ldflags "-X github.com/NicolasGuilloux/sunlight/internal/version.Version=v0.1.0"
var Version = "dev"

// APIVersion is the version of the HTTP API exposed under /v1.
// 2: "store" became "provider" (game, download, library, events), launch,
// stop, sessions, providers and game details were added.
const APIVersion = 2
