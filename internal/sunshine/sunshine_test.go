package sunshine

import (
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/tlscert"
)

func newCert(t *testing.T, name string) (pemText string, der []byte) {
	t.Helper()
	certPEM, _, err := tlscert.Generate(name, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := pem.Decode(certPEM)
	if _, err := x509.ParseCertificate(b.Bytes); err != nil {
		t.Fatal(err)
	}
	return string(certPEM), b.Bytes
}

func TestParseConfig(t *testing.T) {
	conf := ParseConfig([]byte(`# Sunshine
sunshine_name = Steam Headless   # trailing comment
cert = /etc/sunshine/server.pem
pkey=keys/server.key
file_state = state/sunshine_state.json
credentials_file = creds.json
global_prep_cmd = [{"do":"a",
  "undo":"b"}]
empty =
locale = fr
`))
	want := map[string]string{"sunshine_name": "Steam Headless", "cert": "/etc/sunshine/server.pem", "pkey": "keys/server.key",
		"file_state": "state/sunshine_state.json", "credentials_file": "creds.json", "locale": "fr"}
	for k, v := range want {
		if conf[k] != v {
			t.Errorf("%s = %q, want %q", k, conf[k], v)
		}
	}
	if !strings.Contains(conf["global_prep_cmd"], `"undo":"b"`) {
		t.Errorf("multi-line list = %q", conf["global_prep_cmd"])
	}
	if _, ok := conf["empty"]; ok {
		t.Error("empty value kept")
	}
}

func TestResolve(t *testing.T) {
	dir := filepath.Join(string(filepath.Separator)+"home", "u", ".config", "sunshine")
	p := Resolve(dir, nil)
	if p.Cert != filepath.Join(dir, "credentials", "cacert.pem") || p.Key != filepath.Join(dir, "credentials", "cakey.pem") ||
		p.State != filepath.Join(dir, "sunshine_state.json") || p.Credentials != p.State {
		t.Errorf("defaults: %+v", p)
	}
	abs := filepath.Join(string(filepath.Separator)+"etc", "server.pem")
	p = Resolve(dir, map[string]string{"cert": abs, "pkey": "keys/k.pem", "file_state": "s.json", "credentials_file": "c.json"})
	if p.Cert != abs || p.Key != filepath.Join(dir, "keys", "k.pem") || p.State != filepath.Join(dir, "s.json") ||
		p.Credentials != filepath.Join(dir, "c.json") {
		t.Errorf("custom: %+v", p)
	}
	if p := Resolve(dir, map[string]string{"cert": `C:\Sunshine\cert.pem`}); p.Cert != `C:\Sunshine\cert.pem` {
		t.Errorf("windows path: %q", p.Cert)
	}
}

func TestLocate(t *testing.T) {
	dir := t.TempDir()
	if _, ok := Locate(filepath.Join(dir, "nope", "sunshine.conf"), "", "", ""); !ok {
		t.Error("explicit config file must be used even when missing")
	}
	os.WriteFile(filepath.Join(dir, "sunshine.conf"), []byte("file_state = st.json\ncert = c.pem\n"), 0o644)
	p, ok := Locate(dir, "", "", "")
	if !ok || p.ConfigFile != filepath.Join(dir, "sunshine.conf") || p.State != filepath.Join(dir, "st.json") || p.Cert != filepath.Join(dir, "c.pem") {
		t.Fatalf("Locate(dir) = %+v %v", p, ok)
	}
	// --sunshine-state alone: its directory is the config directory, the
	// flag wins over file_state.
	state := filepath.Join(dir, "other.json")
	p, _ = Locate("", "", state, "")
	if p.State != state || p.ConfigDir != dir || p.Cert != filepath.Join(dir, "c.pem") {
		t.Fatalf("Locate(state) = %+v", p)
	}
	// NixOS: sunshine.conf in the Nix store, relative paths in the config
	// directory.
	store := filepath.Join(t.TempDir(), "sunshine.conf")
	os.WriteFile(store, []byte("file_apps = /nix/store/x-apps.json\n"), 0o444)
	p, _ = Locate(store, dir, "", "")
	if p.ConfigFile != store || p.ConfigDir != dir || p.State != filepath.Join(dir, "sunshine_state.json") || p.Apps != "/nix/store/x-apps.json" {
		t.Fatalf("Locate(file, dir) = %+v", p)
	}
	// Found next to the Steam root (steam-headless: one home for both).
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, ".config", "sunshine"), 0o755)
	os.WriteFile(filepath.Join(home, ".config", "sunshine", "sunshine_state.json"), []byte(`{}`), 0o600)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	if p, ok := Locate("", "", "", filepath.Join(home, ".local", "share", "Steam")); !ok || p.ConfigDir != filepath.Join(home, ".config", "sunshine") {
		if !strings.Contains(strings.Join(ConfigDirs(""), ","), "Program Files") { // not on Windows
			t.Fatalf("Locate(steam root) = %+v %v", p, ok)
		}
	}
}

func stateJSON(t *testing.T, v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseStateCurrentFormat(t *testing.T) {
	c1, d1 := newCert(t, "iphone")
	c2, _ := newCert(t, "mac")
	c3, d3 := newCert(t, "vm")
	// As Sunshine (Boost property tree) writes it: every value is a string.
	data := stateJSON(t, map[string]any{"root": map[string]any{
		"uniqueid": "3CD6617F",
		"named_devices": []map[string]string{
			{"name": "iPhone", "cert": c1, "uuid": "UUID-1", "enabled": "true"},
			{"name": "Mac", "cert": c2, "uuid": "UUID-2", "enabled": "false"},
			{"name": "VM", "cert": c3, "uuid": "UUID-3"}, // before "enabled" existed
			{"name": "broken", "cert": "not a certificate", "uuid": "UUID-4"},
		},
	}})
	st, err := ParseState(data)
	if err != nil {
		t.Fatal(err)
	}
	if st.UniqueID != "3CD6617F" || len(st.Devices) != 3 {
		t.Fatalf("state = %+v", st)
	}
	if d := st.Devices[0]; d.ID() != "sunshine:UUID-1" || d.Name != "iPhone" || !d.Enabled || string(d.DER) != string(d1) {
		t.Errorf("device 0 = %+v", d)
	}
	if st.Devices[1].Enabled {
		t.Error(`"enabled": "false" must disable the device`)
	}
	if !st.Devices[2].Enabled || string(st.Devices[2].DER) != string(d3) {
		t.Error("missing enabled means enabled")
	}
	// JSON booleans work too.
	data = stateJSON(t, map[string]any{"root": map[string]any{"uniqueid": "x",
		"named_devices": []map[string]any{{"name": "a", "cert": c1, "uuid": "U", "enabled": false}}}})
	if st, _ := ParseState(data); len(st.Devices) != 1 || st.Devices[0].Enabled {
		t.Errorf("bool enabled: %+v", st)
	}
}

func TestParseStateOldFormatAndEmpty(t *testing.T) {
	c1, d1 := newCert(t, "old1")
	c2, d2 := newCert(t, "old2")
	// Before v0.21: devices keyed by Moonlight's uniqueid with a list of certificates.
	data := stateJSON(t, map[string]any{"root": map[string]any{
		"uniqueid": "AB",
		"devices": []map[string]any{
			{"uniqueid": "0123456789ABCDEF", "certs": []string{c1, c2}},
			{"uniqueid": "empty", "certs": ""},
		},
	}})
	st, err := ParseState(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Devices) != 2 || string(st.Devices[0].DER) != string(d1) || string(st.Devices[1].DER) != string(d2) {
		t.Fatalf("devices = %+v", st.Devices)
	}
	if !strings.HasPrefix(st.Devices[0].UUID, "legacy-") || st.Devices[0].UUID == st.Devices[1].UUID || !st.Devices[0].Enabled {
		t.Errorf("legacy ids = %q %q", st.Devices[0].UUID, st.Devices[1].UUID)
	}
	// Stable across reads.
	if st2, _ := ParseState(data); st2.Devices[0].UUID != st.Devices[0].UUID {
		t.Error("legacy id changed between reads")
	}
	// Boost writes an empty list as "".
	st, err = ParseState([]byte(`{"root":{"uniqueid":"X","named_devices":""}}`))
	if err != nil || st.UniqueID != "X" || len(st.Devices) != 0 {
		t.Errorf("empty list: %+v %v", st, err)
	}
	if _, err := ParseState([]byte(`{"username":"a"}`)); err != ErrNoRoot {
		t.Errorf("no root: %v", err)
	}
	if _, err := ParseState([]byte(`{"root":`)); err == nil {
		t.Error("truncated file parsed")
	}
}

func writeState(t *testing.T, path string, devs ...map[string]string) {
	t.Helper()
	if devs == nil {
		devs = []map[string]string{}
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, stateJSON(t, map[string]any{"root": map[string]any{"uniqueid": "U", "named_devices": devs}}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

func TestDevicesReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sunshine_state.json")
	c1, d1 := newCert(t, "a")
	c2, d2 := newCert(t, "b")
	writeState(t, path, map[string]string{"name": "A", "cert": c1, "uuid": "1"}, map[string]string{"name": "B", "cert": c2, "uuid": "2"})
	d := OpenDevices(path, nil)
	if !d.Readable() || d.UniqueID() != "U" || len(d.List()) != 2 {
		t.Fatalf("open: readable=%v list=%v", d.Readable(), d.List())
	}
	var removed []string
	d.OnRemove(func(id string) { removed = append(removed, id) })
	if dev, ok := d.Lookup(d1); !ok || dev.Name != "A" {
		t.Fatal("A not found")
	}
	if _, ok := d.Lookup([]byte("unknown")); ok {
		t.Fatal("unknown certificate accepted")
	}

	// B unpaired in Sunshine: refused at the next lookup, listeners called.
	writeState(t, path, map[string]string{"name": "A", "cert": c1, "uuid": "1"})
	if _, ok := d.Lookup(d2); ok {
		t.Fatal("unpaired device still accepted")
	}
	if len(removed) != 1 || removed[0] != "sunshine:2" {
		t.Fatalf("removed = %v", removed)
	}

	// A disabled: same.
	writeState(t, path, map[string]string{"name": "A", "cert": c1, "uuid": "1", "enabled": "false"})
	d.Refresh()
	if _, ok := d.Lookup(d1); ok || len(removed) != 2 || removed[1] != "sunshine:1" {
		t.Fatalf("disabled device: removed = %v", removed)
	}

	// A file caught half-written keeps the last list.
	writeState(t, path, map[string]string{"name": "A", "cert": c1, "uuid": "1"})
	d.Refresh()
	os.WriteFile(path, []byte(`{"root":{"uniqueid":"U","named_dev`), 0o600)
	if _, ok := d.Lookup(d1); !ok || d.Readable() {
		t.Fatalf("partial file: lookup must keep A, readable=%v", d.Readable())
	}
	// File removed (Sunshine reset): nobody is paired.
	os.Remove(path)
	if _, ok := d.Lookup(d1); ok {
		t.Fatal("device accepted after the state file was removed")
	}
	if want := []string{"sunshine:2", "sunshine:1", "sunshine:1"}; strings.Join(removed, ",") != strings.Join(want, ",") {
		t.Fatalf("removed = %v, want %v", removed, want)
	}
}

func TestDevicesMissingFile(t *testing.T) {
	d := OpenDevices(filepath.Join(t.TempDir(), "none.json"), nil)
	if d.Readable() || len(d.List()) != 0 {
		t.Fatal("missing file must give no devices and not readable")
	}
}
