// Package sunshine reads Sunshine's files: where its configuration lives,
// its TLS certificate and key, the Moonlight clients paired with it
// (sunshine_state.json) and its apps (apps.json). The only write is adding
// the Sunlight app to apps.json, when the user asks for it (see Launcher).
//
// Formats, from Sunshine's source (src/config.cpp, src/nvhttp.cpp,
// src/platform/*/misc.cpp):
//   - Config directory ("appdata"): Linux and macOS $CONFIGURATION_DIRECTORY/sunshine,
//     $XDG_CONFIG_HOME/sunshine, else ~/.config/sunshine (Flatpak:
//     ~/.var/app/dev.lizardbyte.app.Sunshine/config/sunshine); Windows: the
//     "config" folder next to sunshine.exe, C:\Program Files\Sunshine\config.
//   - sunshine.conf: "name = value" lines, "#" starts a comment, no quoting.
//     cert, pkey, file_state, file_apps and credentials_file are paths;
//     relative paths are relative to the config directory. Defaults:
//     credentials/cacert.pem, credentials/cakey.pem, sunshine_state.json,
//     apps.json; credentials_file defaults to
//     file_state and only holds the web UI login, which Sunlight never reads.
//   - sunshine_state.json (Boost property tree JSON: every value is a string,
//     an empty list is written as ""):
//     current  {"root": {"uniqueid": "...", "named_devices": [{"name", "cert", "uuid", "enabled"}]}}
//     ("enabled" since 2025, "true"/"false", missing means enabled);
//     before v0.21 {"root": {"uniqueid": "...", "devices": [{"uniqueid", "certs": ["PEM", ...]}]}}.
package sunshine

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Paths are Sunshine's files used by Sunlight.
type Paths struct {
	ConfigDir   string // Sunshine's config directory
	ConfigFile  string // sunshine.conf ("" when there is none)
	Cert        string // server certificate (PEM), `cert`
	Key         string // its private key (PEM), `pkey`
	State       string // paired clients and unique id, `file_state`
	Apps        string // the apps Moonlight can stream, `file_apps`
	Credentials string // web UI login, `credentials_file` (never read)
}

// ConfigDirs lists the usual Sunshine config directories, most likely first.
// steamRoot helps inside steam-headless, where Sunshine and Steam share a home.
func ConfigDirs(steamRoot string) []string {
	var out []string
	add := func(p string) {
		if p == "" {
			return
		}
		for _, o := range out {
			if o == p {
				return
			}
		}
		out = append(out, p)
	}
	if runtime.GOOS == "windows" {
		for _, env := range []string{"ProgramFiles", "ProgramW6432"} {
			if pf := os.Getenv(env); pf != "" {
				add(filepath.Join(pf, "Sunshine", "config"))
			}
		}
		add(`C:\Program Files\Sunshine\config`)
		return out
	}
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		add(filepath.Join(d, "sunshine"))
	}
	home, _ := os.UserHomeDir()
	if home != "" {
		add(filepath.Join(home, ".config", "sunshine"))
		add(filepath.Join(home, ".var", "app", "dev.lizardbyte.app.Sunshine", "config", "sunshine"))
	}
	if steamRoot != "" {
		// Steam root is usually <home>/.local/share/Steam or <home>/.steam/steam.
		for _, up := range []string{"../../..", "../.."} {
			add(filepath.Clean(filepath.Join(steamRoot, up, ".config", "sunshine")))
		}
	}
	add("/home/default/.config/sunshine") // Josh5's steam-headless image
	return out
}

// Locate finds Sunshine's files. config is a sunshine.conf path or a config
// directory, configDir the config directory when sunshine.conf lives
// elsewhere (NixOS passes a sunshine.conf from the Nix store, while relative
// paths still point into ~/.config/sunshine), state a sunshine_state.json
// path (all optional, flags); without them the usual directories are
// searched for sunshine.conf or sunshine_state.json. ok is false when no
// Sunshine config directory exists.
func Locate(config, configDir, state, steamRoot string) (Paths, bool) {
	var dir, file string
	switch {
	case config != "":
		if fi, err := os.Stat(config); err == nil && fi.IsDir() {
			dir = config
		} else {
			dir, file = filepath.Dir(config), config
		}
	case state != "":
		dir = filepath.Dir(state)
	default:
		for _, d := range ConfigDirs(steamRoot) {
			if exists(filepath.Join(d, "sunshine.conf")) || exists(filepath.Join(d, "sunshine_state.json")) {
				dir = d
				break
			}
		}
	}
	if configDir != "" {
		dir = configDir
	}
	if dir == "" {
		return Paths{}, false
	}
	if file == "" && exists(filepath.Join(dir, "sunshine.conf")) {
		file = filepath.Join(dir, "sunshine.conf")
	}
	var conf map[string]string
	if file != "" {
		if b, err := os.ReadFile(file); err == nil {
			conf = ParseConfig(b)
		}
	}
	p := Resolve(dir, conf)
	p.ConfigFile = file
	if state != "" {
		p.State = state
	}
	return p, true
}

// Resolve applies Sunshine's defaults and relative-path rule to conf.
func Resolve(dir string, conf map[string]string) Paths {
	path := func(key, def string) string {
		v := conf[key]
		if v == "" {
			v = def
		}
		if !filepath.IsAbs(v) && !isWindowsAbs(v) {
			v = filepath.Join(dir, v)
		}
		return v
	}
	p := Paths{
		ConfigDir: dir,
		Cert:      path("cert", filepath.Join("credentials", "cacert.pem")),
		Key:       path("pkey", filepath.Join("credentials", "cakey.pem")),
		State:     path("file_state", "sunshine_state.json"),
		Apps:      path("file_apps", "apps.json"),
	}
	p.Credentials = p.State
	if conf["credentials_file"] != "" {
		p.Credentials = path("credentials_file", "")
	}
	return p
}

// isWindowsAbs reports a drive path (C:\...) also when not running on Windows.
func isWindowsAbs(p string) bool {
	return len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

// ParseConfig reads sunshine.conf the way Sunshine does: "name = value",
// comments from "#" to the end of the line, surrounding spaces trimmed. A
// value starting with "[" may span lines until the matching "]".
func ParseConfig(data []byte) map[string]string {
	out := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	var key string
	var list strings.Builder
	depth := 0
	for sc.Scan() {
		line := sc.Text()
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		if depth > 0 { // inside a multi-line list
			list.WriteString("\n" + line)
			depth += strings.Count(line, "[") - strings.Count(line, "]")
			if depth <= 0 {
				out[key] = strings.TrimSpace(list.String())
				depth = 0
			}
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if !ok || name == "" || value == "" {
			continue
		}
		if strings.HasPrefix(value, "[") {
			if d := strings.Count(value, "[") - strings.Count(value, "]"); d > 0 {
				key, depth = name, d
				list.Reset()
				list.WriteString(value)
				continue
			}
		}
		out[name] = value
	}
	return out
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// Device is a Moonlight client paired with Sunshine.
type Device struct {
	UUID    string // Sunshine's device uuid ("legacy-<hash>" for the old format)
	Name    string
	Enabled bool
	DER     []byte // client certificate
}

// ID is the device identity used by Sunlight ("sunshine:<uuid>").
func (d Device) ID() string { return "sunshine:" + d.UUID }

// State is the part of sunshine_state.json Sunlight uses.
type State struct {
	UniqueID string
	Devices  []Device
}

// ErrNoRoot means the file holds no "root" object (not a Sunshine state file).
var ErrNoRoot = errors.New("sunshine state: no root object")

// ParseState reads both sunshine_state.json formats. Certificates that do not
// parse are skipped, as Sunshine does.
func ParseState(data []byte) (State, error) {
	var top struct {
		Root json.RawMessage `json:"root"`
	}
	if err := json.Unmarshal(data, &top); err != nil {
		return State{}, fmt.Errorf("sunshine state: %w", err)
	}
	var root struct {
		UniqueID     string          `json:"uniqueid"`
		NamedDevices json.RawMessage `json:"named_devices"`
		Devices      json.RawMessage `json:"devices"`
	}
	if len(top.Root) == 0 || json.Unmarshal(top.Root, &root) != nil {
		return State{}, ErrNoRoot
	}
	st := State{UniqueID: root.UniqueID}

	// Old format first, like Sunshine's import, then the current one.
	for _, raw := range list(root.Devices) {
		var dev struct {
			Certs json.RawMessage `json:"certs"`
		}
		if json.Unmarshal(raw, &dev) != nil {
			continue
		}
		for _, c := range list(dev.Certs) {
			var pemText string
			if json.Unmarshal(c, &pemText) != nil {
				continue
			}
			if der := certDER(pemText); der != nil {
				sum := sha256.Sum256(der)
				st.Devices = append(st.Devices, Device{UUID: "legacy-" + hex.EncodeToString(sum[:8]), Enabled: true, DER: der})
			}
		}
	}
	for _, raw := range list(root.NamedDevices) {
		var dev struct {
			Name    string          `json:"name"`
			Cert    string          `json:"cert"`
			UUID    string          `json:"uuid"`
			Enabled json.RawMessage `json:"enabled"`
		}
		if json.Unmarshal(raw, &dev) != nil {
			continue
		}
		der := certDER(dev.Cert)
		if der == nil || dev.UUID == "" {
			continue
		}
		st.Devices = append(st.Devices, Device{UUID: dev.UUID, Name: dev.Name, Enabled: flexBool(dev.Enabled, true), DER: der})
	}
	return st, nil
}

// list returns the elements of a JSON array; "" (Boost's empty list), null
// or anything else gives none.
func list(raw json.RawMessage) []json.RawMessage {
	var out []json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

// flexBool reads true/false written as a JSON boolean or as a string.
func flexBool(raw json.RawMessage, def bool) bool {
	var b bool
	if json.Unmarshal(raw, &b) == nil {
		return b
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "true", "1", "yes", "on":
			return true
		case "false", "0", "no", "off":
			return false
		}
	}
	return def
}

// certDER returns the DER of the first certificate in a PEM text.
func certDER(text string) []byte {
	rest := []byte(text)
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			return nil
		}
		if block.Type == "CERTIFICATE" {
			if _, err := x509.ParseCertificate(block.Bytes); err != nil {
				return nil
			}
			return block.Bytes
		}
	}
}
