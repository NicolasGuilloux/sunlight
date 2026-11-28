package steam

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
	"github.com/NicolasGuilloux/sunlight/internal/vdf"
)

// AppManifest is the subset of steamapps/appmanifest_<appid>.acf we use.
type AppManifest struct {
	AppID           uint32
	Name            string
	InstallDir      string
	StateFlags      StateFlags
	SizeOnDisk      int64
	BytesToDownload int64
	BytesDownloaded int64
	BytesToStage    int64
	BytesStaged     int64
	BuildID         string
	TargetBuildID   string
	LastUpdated     int64 // unix seconds
	LastPlayed      int64 // unix seconds

	// Filled by the scanner.
	Library string    // library root (the folder containing steamapps)
	Path    string    // manifest file path
	ModTime time.Time // manifest mtime
}

// ParseAppManifest parses the contents of an .acf file.
func ParseAppManifest(data []byte) (AppManifest, error) {
	root, err := vdf.ParseBytes(data)
	if err != nil {
		return AppManifest{}, err
	}
	st := root.Child("AppState")
	if st == nil {
		return AppManifest{}, fmt.Errorf("appmanifest: missing AppState section")
	}
	id, err := strconv.ParseUint(st.String("appid"), 10, 32)
	if err != nil || id == 0 {
		return AppManifest{}, fmt.Errorf("appmanifest: invalid appid %q", st.String("appid"))
	}
	return AppManifest{
		AppID:           uint32(id),
		Name:            st.String("name"),
		InstallDir:      st.String("installdir"),
		StateFlags:      StateFlags(st.Int64("StateFlags")),
		SizeOnDisk:      st.Int64("SizeOnDisk"),
		BytesToDownload: st.Int64("BytesToDownload"),
		BytesDownloaded: st.Int64("BytesDownloaded"),
		BytesToStage:    st.Int64("BytesToStage"),
		BytesStaged:     st.Int64("BytesStaged"),
		BuildID:         st.String("buildid"),
		TargetBuildID:   st.String("TargetBuildID"),
		LastUpdated:     st.Int64("LastUpdated"),
		LastPlayed:      st.Int64("LastPlayed"),
	}, nil
}

// ReadAppManifest reads and parses a manifest file.
func ReadAppManifest(path string) (AppManifest, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return AppManifest{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return AppManifest{}, err
	}
	m, err := ParseAppManifest(data)
	if err != nil {
		return AppManifest{}, fmt.Errorf("%s: %w", path, err)
	}
	m.Path = path
	m.ModTime = fi.ModTime()
	m.Library = filepath.Dir(filepath.Dir(path))
	return m, nil
}

var manifestName = regexp.MustCompile(`^appmanifest_(\d+)\.acf$`)

// ManifestPaths lists the appmanifest files of a library root.
func ManifestPaths(library string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(library, "steamapps"))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && manifestName.MatchString(e.Name()) {
			out = append(out, filepath.Join(library, "steamapps", e.Name()))
		}
	}
	return out, nil
}

// ManifestPath returns where Steam writes the manifest of appid in library.
func ManifestPath(library string, appid uint32) string {
	return filepath.Join(library, "steamapps", fmt.Sprintf("appmanifest_%d.acf", appid))
}

// Installed reports whether the game files are fully present.
func (m AppManifest) Installed() bool { return m.StateFlags.Has(FlagFullyInstalled) }

// State derives the provider state from the flags alone. The tracker refines
// it with download activity (byte counters moving) since Steam does not
// always persist the "downloading" bits to disk.
func (m AppManifest) State() provider.State { return m.StateFlags.State() }

// Progress returns the download counters of the manifest.
func (m AppManifest) Progress() provider.Progress {
	p := provider.Progress{
		BytesDownloaded: m.BytesDownloaded,
		BytesTotal:      m.BytesToDownload,
		BytesStaged:     m.BytesStaged,
		BytesToStage:    m.BytesToStage,
	}
	if m.BytesToDownload > 0 {
		p.Percent = 100 * float64(m.BytesDownloaded) / float64(m.BytesToDownload)
		if p.Percent > 100 {
			p.Percent = 100
		}
	}
	return p
}
