package steam

import (
	"strings"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// StateFlags is the EAppState bitfield stored in appmanifest files.
type StateFlags uint32

// EAppState values, from the Steamworks SDK (steamclientpublic.h).
const (
	FlagInvalid        StateFlags = 0
	FlagUninstalled    StateFlags = 1 << 0
	FlagUpdateRequired StateFlags = 1 << 1
	FlagFullyInstalled StateFlags = 1 << 2
	FlagEncrypted      StateFlags = 1 << 3
	FlagLocked         StateFlags = 1 << 4
	FlagFilesMissing   StateFlags = 1 << 5
	FlagAppRunning     StateFlags = 1 << 6
	FlagFilesCorrupt   StateFlags = 1 << 7
	FlagUpdateRunning  StateFlags = 1 << 8
	FlagUpdatePaused   StateFlags = 1 << 9
	FlagUpdateStarted  StateFlags = 1 << 10
	FlagUninstalling   StateFlags = 1 << 11
	FlagBackupRunning  StateFlags = 1 << 12
	FlagReconfiguring  StateFlags = 1 << 16
	FlagValidating     StateFlags = 1 << 17
	FlagAddingFiles    StateFlags = 1 << 18
	FlagPreallocating  StateFlags = 1 << 19
	FlagDownloading    StateFlags = 1 << 20
	FlagStaging        StateFlags = 1 << 21
	FlagCommitting     StateFlags = 1 << 22
	FlagUpdateStopping StateFlags = 1 << 23
)

var flagNames = []struct {
	f    StateFlags
	name string
}{
	{FlagUninstalled, "Uninstalled"}, {FlagUpdateRequired, "UpdateRequired"},
	{FlagFullyInstalled, "FullyInstalled"}, {FlagEncrypted, "Encrypted"},
	{FlagLocked, "Locked"}, {FlagFilesMissing, "FilesMissing"},
	{FlagAppRunning, "AppRunning"}, {FlagFilesCorrupt, "FilesCorrupt"},
	{FlagUpdateRunning, "UpdateRunning"}, {FlagUpdatePaused, "UpdatePaused"},
	{FlagUpdateStarted, "UpdateStarted"}, {FlagUninstalling, "Uninstalling"},
	{FlagBackupRunning, "BackupRunning"}, {FlagReconfiguring, "Reconfiguring"},
	{FlagValidating, "Validating"}, {FlagAddingFiles, "AddingFiles"},
	{FlagPreallocating, "Preallocating"}, {FlagDownloading, "Downloading"},
	{FlagStaging, "Staging"}, {FlagCommitting, "Committing"},
	{FlagUpdateStopping, "UpdateStopping"},
}

// Has reports whether all bits of f are set.
func (s StateFlags) Has(f StateFlags) bool { return s&f == f }

func (s StateFlags) any(f StateFlags) bool { return s&f != 0 }

// String lists the set flags, e.g. "UpdateRequired|FullyInstalled".
func (s StateFlags) String() string {
	if s == 0 {
		return "Invalid"
	}
	var parts []string
	for _, n := range flagNames {
		if s.Has(n.f) {
			parts = append(parts, n.name)
		}
	}
	return strings.Join(parts, "|")
}

// busyFlags are set while the client actively works on the app.
const busyFlags = FlagUpdateRunning | FlagDownloading | FlagStaging | FlagCommitting |
	FlagPreallocating | FlagAddingFiles | FlagValidating | FlagReconfiguring

// State maps the flags to a provider state. Common values seen in manifests:
//
//	4    FullyInstalled                         -> installed
//	6    UpdateRequired|FullyInstalled          -> update_required
//	1026 UpdateRequired|UpdateStarted           -> queued (downloading if bytes move)
//	1030 UpdateRequired|FullyInstalled|Started  -> queued update
//	1542 ...|UpdatePaused                       -> paused
func (s StateFlags) State() provider.State {
	switch {
	case s.any(FlagUninstalling):
		return provider.StateUninstalling
	case s.any(FlagUpdatePaused):
		return provider.StatePaused
	case s.any(busyFlags):
		return provider.StateDownloading
	case s.any(FlagUpdateStarted):
		return provider.StateQueued
	case s.any(FlagUpdateRequired):
		if s.Has(FlagFullyInstalled) {
			return provider.StateUpdateRequired
		}
		return provider.StateQueued
	case s.Has(FlagFullyInstalled):
		return provider.StateInstalled
	default:
		return provider.StateNotInstalled
	}
}
