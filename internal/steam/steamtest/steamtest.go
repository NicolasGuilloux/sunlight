// Package steamtest builds fake Steam installations on disk for tests.
package steamtest

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Fixtures returns the directory holding the sample appmanifest files.
func Fixtures() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "testdata", "manifests")
}

// Install is a fake Steam install: Root is the Steam root (a library itself)
// and Extra is a second library folder.
type Install struct {
	Root  string
	Extra string
}

// New creates a Steam root and a second library under t.TempDir(), writes
// libraryfolders.vdf, and copies the fixture manifests: rootApps go to the
// root library and extraApps to the second one.
func New(t testing.TB, rootApps, extraApps []string) Install {
	t.Helper()
	base := t.TempDir()
	in := Install{Root: filepath.Join(base, "Steam"), Extra: filepath.Join(base, "games", "SteamLibrary")}
	for _, d := range []string{in.Root, in.Extra} {
		if err := os.MkdirAll(filepath.Join(d, "steamapps", "common"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	vdf := fmt.Sprintf(`"libraryfolders"
{
	"0"
	{
		"path"		"%s"
		"label"		""
		"apps"
		{
		}
	}
	"1"
	{
		"path"		"%s"
		"label"		"Games"
		"apps"
		{
		}
	}
}
`, escape(in.Root), escape(in.Extra))
	in.write(t, filepath.Join(in.Root, "steamapps", "libraryfolders.vdf"), vdf)
	for _, id := range rootApps {
		in.CopyManifest(t, id, in.Root)
	}
	for _, id := range extraApps {
		in.CopyManifest(t, id, in.Extra)
	}
	return in
}

func escape(p string) string { return strings.ReplaceAll(p, `\`, `\\`) }

// CopyManifest copies fixture appmanifest_<id>.acf into the library.
func (in Install) CopyManifest(t testing.TB, id, library string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(Fixtures(), "appmanifest_"+id+".acf"))
	if err != nil {
		t.Fatal(err)
	}
	in.write(t, filepath.Join(library, "steamapps", "appmanifest_"+id+".acf"), string(data))
}

// WriteManifest writes a minimal manifest with the given fields.
func (in Install) WriteManifest(t testing.TB, library string, appid int, name string, flags int, toDownload, downloaded int64) {
	t.Helper()
	in.write(t, filepath.Join(library, "steamapps", fmt.Sprintf("appmanifest_%d.acf", appid)), fmt.Sprintf(`"AppState"
{
	"appid"		"%d"
	"name"		"%s"
	"installdir"		"%s"
	"StateFlags"		"%d"
	"SizeOnDisk"		"%d"
	"BytesToDownload"		"%d"
	"BytesDownloaded"		"%d"
}
`, appid, name, name, flags, downloaded, toDownload, downloaded))
}

// RemoveManifest deletes the manifest of appid from library.
func (in Install) RemoveManifest(t testing.TB, library string, appid int) {
	t.Helper()
	if err := os.Remove(filepath.Join(library, "steamapps", fmt.Sprintf("appmanifest_%d.acf", appid))); err != nil {
		t.Fatal(err)
	}
}

func (in Install) write(t testing.TB, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
