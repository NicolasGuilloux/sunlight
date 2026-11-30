package steam

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// Ways to uninstall a game, or cancel a download (Config.Uninstall).
//
// steam://uninstall/<appid> always opens Steam's confirmation dialog on
// the PC, which no client can answer (seen on Mewenn, 2026-11-30: a
// cancelled download waited for a click). A stopped client keeps no
// state outside the manifests: with the client down, removing the app's
// manifest and folders is what an uninstall does, and the client starts
// without the game. So the restart mode removes them during a client
// restart, deferred like the installs into a library (no game or stream).
const (
	// UninstallAuto: restart with LibraryInstallManifest (client restarts
	// are already accepted) and no RestartCmd, else dialog.
	UninstallAuto = "auto"
	// UninstallDialog: steam://uninstall; Steam asks on the PC.
	UninstallDialog = "dialog"
	// UninstallRestart: remove the manifest and files while the client
	// restarts; no dialog. Proton prefixes (compatdata, where the saves
	// of many games are) are kept.
	UninstallRestart = "restart"
)

// ValidUninstall checks a Config.Uninstall value ("" is auto).
func ValidUninstall(mode string) error {
	switch mode {
	case "", UninstallAuto, UninstallDialog, UninstallRestart:
		return nil
	}
	return fmt.Errorf("steam uninstall %q: want auto, dialog or restart", mode)
}

var errRemoving = fmt.Errorf("%w: the game is being uninstalled (Steam restarts first)", provider.ErrBusy)

// removesFiles reports whether uninstalls remove the files during a client
// restart (UninstallRestart, or auto).
func (s *Provider) removesFiles() bool {
	switch s.cfg.Uninstall {
	case UninstallRestart:
		return true
	case UninstallDialog:
		return false
	}
	return s.cfg.LibraryInstall == LibraryInstallManifest && s.cfg.RestartCmd == ""
}

// requestRemoval uninstalls the app of m (cancel: its download) at the next
// client restart.
func (s *Provider) requestRemoval(m AppManifest, cancel bool) provider.Download {
	d := s.tracker.RequestRemoval(m, cancel)
	what := "uninstall"
	if cancel {
		what = "install cancel"
	}
	s.log.Info(what+" requested: steam restarts to remove the files", "appid", m.AppID, "name", m.Name, "library", m.Library)
	s.scheduleRestart()
	return d
}

// removeApps removes the manifests and folders of the pending removals,
// while the client is down.
func (s *Provider) removeApps(ids []uint32) {
	for _, id := range ids {
		m, shared, ok := s.tracker.removal(id)
		if !ok {
			continue
		}
		if err := removeAppFiles(m, shared); err != nil {
			s.log.Warn("steam uninstall failed", "appid", id, "name", m.Name, "err", err.Error())
			s.tracker.dropRemoval(id)
			continue
		}
		s.log.Info("steam app removed", "appid", id, "name", m.Name, "library", m.Library, "kept_install_dir", shared)
	}
	s.tracker.Scan() // the manifests are gone: uninstall.finished or install.cancelled
}

// trashPrefix names the folders being deleted in the background.
const trashPrefix = ".sunlight-removed-"

// removeAppFiles deletes the manifest of m, then moves its folders (the
// install folder unless keepInstallDir, the download, shader cache and
// workshop content) to a trash folder deleted in the background: the
// manifest is what the client looks at, the rest may take a while.
func removeAppFiles(m AppManifest, keepInstallDir bool) error {
	if m.Path == "" || filepath.Base(m.Path) != fmt.Sprintf("appmanifest_%d.acf", m.AppID) {
		return fmt.Errorf("unexpected manifest path %q", m.Path)
	}
	steamapps := filepath.Dir(m.Path)
	if err := os.Remove(m.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	id := strconv.FormatUint(uint64(m.AppID), 10)
	os.Remove(filepath.Join(steamapps, "workshop", "appworkshop_"+id+".acf"))
	dirs := []string{
		filepath.Join(steamapps, "downloading", id),
		filepath.Join(steamapps, "temp", id),
		filepath.Join(steamapps, "shadercache", id),
		filepath.Join(steamapps, "workshop", "content", id),
	}
	if !keepInstallDir && validInstallDir(m.InstallDir) {
		dirs = append(dirs, filepath.Join(steamapps, "common", m.InstallDir))
	}
	trash := filepath.Join(steamapps, fmt.Sprintf("%s%s-%d", trashPrefix, id, time.Now().UnixNano()))
	for i, d := range dirs {
		if _, err := os.Lstat(d); err != nil {
			continue
		}
		if err := os.MkdirAll(trash, 0o755); err == nil {
			if err := os.Rename(d, filepath.Join(trash, strconv.Itoa(i))); err == nil {
				continue
			}
		}
		go os.RemoveAll(d) // another filesystem: delete in place
	}
	go func() {
		os.RemoveAll(trash)
		// Leftovers of a removal cut short (the server stopped meanwhile).
		old, _ := filepath.Glob(filepath.Join(steamapps, trashPrefix+"*"))
		for _, o := range old {
			os.RemoveAll(o)
		}
	}()
	return nil
}

// validInstallDir accepts a plain folder name (installdir of a manifest).
func validInstallDir(dir string) bool {
	return dir != "" && dir != "." && dir != ".." && !strings.ContainsAny(dir, `/\`) && filepath.Base(dir) == dir
}
