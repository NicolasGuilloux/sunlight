package steam

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/NicolasGuilloux/sunlight/internal/vdf"
)

// LibraryFolder is one entry of libraryfolders.vdf.
type LibraryFolder struct {
	// Index is the folder number in libraryfolders.vdf, as used by the
	// client (localconfig LastInstallFolderIndex); 0 for the Steam root.
	Index     int
	Path      string
	Label     string
	TotalSize int64
	// Apps maps appid to size as recorded by Steam (may be stale).
	Apps map[uint32]int64
}

// ParseLibraryFolders parses libraryfolders.vdf. Both the current format
// (numbered sections with "path", "label" and "apps") and the pre-2021 format
// (numbered keys whose value is the path) are supported.
func ParseLibraryFolders(data []byte) ([]LibraryFolder, error) {
	root, err := vdf.ParseBytes(data)
	if err != nil {
		return nil, err
	}
	lf := root.Child("libraryfolders")
	if lf == nil {
		return nil, errors.New("libraryfolders.vdf: missing libraryfolders section")
	}
	var out []LibraryFolder
	for _, c := range lf.Children {
		idx, err := strconv.Atoi(c.Key)
		if err != nil {
			continue // TimeNextStatsReport, ContentStatsID, ...
		}
		if !c.IsObject() {
			if c.Value != "" {
				out = append(out, LibraryFolder{Index: idx, Path: c.Value})
			}
			continue
		}
		f := LibraryFolder{
			Index:     idx,
			Path:      c.String("path"),
			Label:     c.String("label"),
			TotalSize: c.Int64("totalsize"),
		}
		if f.Path == "" {
			continue
		}
		if apps := c.Child("apps"); apps != nil {
			f.Apps = make(map[uint32]int64, len(apps.Children))
			for _, a := range apps.Children {
				if id, err := strconv.ParseUint(a.Key, 10, 32); err == nil {
					f.Apps[uint32(id)] = apps.Int64(a.Key)
				}
			}
		}
		out = append(out, f)
	}
	return out, nil
}

// LibraryFolders returns the libraries of a Steam installation, with paths
// translated by pm. The Steam root itself is always included first, even if
// libraryfolders.vdf is missing (fresh installs).
func LibraryFolders(root string, pm PathMapper) ([]LibraryFolder, error) {
	var folders []LibraryFolder
	var readErr error
	for _, p := range []string{
		filepath.Join(root, "steamapps", "libraryfolders.vdf"),
		filepath.Join(root, "config", "libraryfolders.vdf"),
	} {
		data, err := os.ReadFile(p)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				readErr = err
			}
			continue
		}
		folders, readErr = ParseLibraryFolders(data)
		break
	}
	for i := range folders {
		folders[i].Path = pm.Map(folders[i].Path)
	}

	out := make([]LibraryFolder, 0, len(folders)+1)
	seen := map[string]bool{}
	add := func(f LibraryFolder) {
		key := normalizePath(f.Path)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, f)
	}
	rootKey := normalizePath(root)
	rootEntry := LibraryFolder{Path: root}
	for _, f := range folders {
		if normalizePath(f.Path) == rootKey || sameFile(f.Path, root) {
			rootEntry = f
			rootEntry.Path = root
		}
	}
	add(rootEntry)
	for _, f := range folders {
		if sameFile(f.Path, root) {
			continue
		}
		add(f)
	}
	return out, readErr
}

func normalizePath(p string) string {
	p = filepath.Clean(p)
	if filepath.Separator == '\\' {
		p = strings.ToLower(p)
	}
	return p
}

func sameFile(a, b string) bool {
	fa, err1 := os.Stat(a)
	fb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(fa, fb)
}
