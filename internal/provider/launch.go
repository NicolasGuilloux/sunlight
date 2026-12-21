package provider

import (
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// LaunchPlan says how to start a game. Providers build it on the server; the
// session runner executes it next to Sunshine (see Launcher).
type LaunchPlan struct {
	Provider string `json:"provider"`
	GameID   string `json:"game_id"`
	Name     string `json:"name"`
	// Command is the argv to run. Empty when the game is already running and
	// the runner only has to attach to it.
	Command []string `json:"command,omitempty"`
	// Env is added to the runner's environment, which already holds what
	// Sunshine passed (SUNSHINE_CLIENT_WIDTH...).
	Env []string `json:"env,omitempty"`
	Dir string   `json:"dir,omitempty"`
	// Detach starts Command in its own session, not tied to the runner. Used
	// when Command may become a long-lived client (`steam` starts the client
	// when it is not running yet).
	Detach bool `json:"detach,omitempty"`
	// StopCommand is run when a WatchHold session ends (stop requested or
	// stream over), without waiting for it to exit.
	StopCommand []string `json:"stop_command,omitempty"`
	// Wrapper is a command the game itself runs inside (gamescope), when
	// the store client starts the game: the client's launch shell (`sunlight
	// steam-launch-shell`) asks the server for it while the session lives.
	Wrapper []string `json:"wrapper,omitempty"`
	Watch   Watch    `json:"watch"`
	// Ready says when the game counts as shown on the display (event
	// game.ready). The zero value uses the default probe (fullscreen).
	Ready ReadyConfig `json:"ready,omitzero"`
}

// WatchKind tells the runner how to know the game is running.
type WatchKind string

const (
	// WatchProcess: the game is Command's process. It ends when the process
	// exits; stopping signals it. Emulators work this way.
	WatchProcess WatchKind = "process"
	// WatchSteam: Command hands the game to the Steam client and returns. The
	// runner follows the processes Steam starts for SteamAppID.
	WatchSteam WatchKind = "steam"
	// WatchHold: nothing to follow (the desktop, Steam Big Picture). Command,
	// when set, is started and not waited for; the session lasts until a
	// stop or the end of the stream, then StopCommand runs.
	WatchHold WatchKind = "hold"
)

// Watch describes how to follow and stop a running game.
type Watch struct {
	Kind       WatchKind `json:"kind"`
	SteamAppID uint32    `json:"steam_appid,omitempty"`
	// InstallDir is the game folder, used on Windows to find the game's
	// processes by executable path.
	InstallDir string `json:"install_dir,omitempty"`
	// StartTimeout is how long to wait for the game processes to appear
	// (WatchSteam). Zero means the runner's default.
	StartTimeout Seconds `json:"start_timeout,omitempty"`
	// AckLog is the Steam client's console log (WatchSteam). With
	// AckTimeout, the runner fails the launch when the client logs nothing
	// about the command within AckTimeout (no ExecuteSteamURL, no
	// GameAction for the app): a client that stopped handling commands,
	// instead of a silent StartTimeout wait. No check when the runner
	// cannot read the file. ConnectionLog, read on that failure, says
	// whether the client is logged off.
	AckLog        string  `json:"ack_log,omitempty"`
	ConnectionLog string  `json:"connection_log,omitempty"`
	AckTimeout    Seconds `json:"ack_timeout,omitempty"`
	// EulaConfig is the Steam user's localconfig.vdf, where the client
	// records an accepted EULA ("<appid>_eula_<n>") as soon as the user
	// accepts it. Steam does not resume a launch that waited on the EULA
	// (Mewenn, 2026-11-30): when the key shows up while the launch waits,
	// the runner sends Command again.
	EulaConfig string `json:"eula_config,omitempty"`
	// PID is the started process (WatchProcess), the leader of the game's
	// process group. Set by the session manager once the game runs, so an
	// orphaned game can still be stopped.
	PID int `json:"pid,omitempty"`
	// CloseURI is the steam:// URI that ends a WatchHold shortcut
	// (steam://close/bigpicture). The server opens it through its Steam
	// launcher (exec or agent) when it stops a session whose runner is gone.
	CloseURI string `json:"close_uri,omitempty"`
}

// Seconds is a duration serialized as a number of seconds.
type Seconds int64

// Duration converts to time.Duration.
func (s Seconds) Duration() time.Duration { return time.Duration(s) * time.Second }

// ---------------------------------------------------------------------------
// Sunshine environment

// SunshineEnv is what Sunshine exports to the commands of an app when a
// stream starts. See "Apps" in the Sunshine documentation.
type SunshineEnv struct {
	AppID              string `json:"app_id,omitempty"`
	AppName            string `json:"app_name,omitempty"`
	Width              int    `json:"width,omitempty"`
	Height             int    `json:"height,omitempty"`
	FPS                int    `json:"fps,omitempty"`
	HDR                bool   `json:"hdr,omitempty"`
	GCMap              string `json:"gcmap,omitempty"`
	HostAudio          bool   `json:"host_audio,omitempty"`
	SOPS               bool   `json:"sops,omitempty"`
	AudioConfiguration string `json:"audio_configuration,omitempty"` // "2.0", "5.1", "7.1"
	// Vars holds every SUNSHINE_* variable as received, for providers that
	// need something not mapped above.
	Vars map[string]string `json:"vars,omitempty"`
}

// SunshinePrefix is the prefix of the variables Sunshine exports.
const SunshinePrefix = "SUNSHINE_"

// SunshineVars returns the SUNSHINE_* variables of environ (os.Environ form).
func SunshineVars(environ []string) map[string]string {
	out := map[string]string{}
	for _, kv := range environ {
		k, v, ok := strings.Cut(kv, "=")
		if ok && strings.HasPrefix(k, SunshinePrefix) {
			out[k] = v
		}
	}
	return out
}

// CurrentSunshineVars reads the SUNSHINE_* variables of this process.
func CurrentSunshineVars() map[string]string { return SunshineVars(os.Environ()) }

// ParseSunshineEnv maps the SUNSHINE_* variables.
func ParseSunshineEnv(vars map[string]string) SunshineEnv {
	num := func(k string) int { n, _ := strconv.Atoi(strings.TrimSpace(vars[k])); return n }
	flag := func(k string) bool {
		b, _ := strconv.ParseBool(strings.TrimSpace(vars[k]))
		return b
	}
	e := SunshineEnv{
		AppID:              vars["SUNSHINE_APP_ID"],
		AppName:            vars["SUNSHINE_APP_NAME"],
		Width:              num("SUNSHINE_CLIENT_WIDTH"),
		Height:             num("SUNSHINE_CLIENT_HEIGHT"),
		FPS:                num("SUNSHINE_CLIENT_FPS"),
		HDR:                flag("SUNSHINE_CLIENT_HDR"),
		GCMap:              vars["SUNSHINE_CLIENT_GCMAP"],
		HostAudio:          flag("SUNSHINE_CLIENT_HOST_AUDIO"),
		SOPS:               flag("SUNSHINE_CLIENT_ENABLE_SOPS"),
		AudioConfiguration: vars["SUNSHINE_CLIENT_AUDIO_CONFIGURATION"],
	}
	if len(vars) > 0 {
		e.Vars = vars
	}
	return e
}

// Placeholders returns the values usable in launch argument templates.
func (e SunshineEnv) Placeholders() map[string]string {
	itoa := func(n int) string {
		if n <= 0 {
			return ""
		}
		return strconv.Itoa(n)
	}
	hdr := "0"
	if e.HDR {
		hdr = "1"
	}
	res := ""
	if e.Width > 0 && e.Height > 0 {
		res = itoa(e.Width) + "x" + itoa(e.Height)
	}
	return map[string]string{
		"width":      itoa(e.Width),
		"height":     itoa(e.Height),
		"fps":        itoa(e.FPS),
		"hdr":        hdr,
		"resolution": res,
		"app_name":   e.AppName,
	}
}

// ExpandArgs splits a template into arguments (whitespace separated, single
// or double quotes group words) and replaces {width}, {height}, {fps}, {hdr},
// {resolution}, {app_name} and the extra placeholders. An argument that
// references an unknown value (no Sunshine stream, for instance) is dropped,
// along with a preceding "-flag" argument that has no '=' when the template
// wrote them as "-flag {value}".
func ExpandArgs(template string, env SunshineEnv, extra map[string]string) []string {
	vals := env.Placeholders()
	for k, v := range extra {
		vals[k] = v
	}
	words := SplitArgs(template)
	var out []string
	for _, w := range words {
		expanded, ok := expandWord(w, vals)
		if !ok {
			// Drop "-w {width}" together when width is unknown.
			if n := len(out); n > 0 && isBareFlag(out[n-1]) && strings.HasPrefix(w, "{") {
				out = out[:n-1]
			}
			continue
		}
		out = append(out, expanded)
	}
	return out
}

func isBareFlag(s string) bool { return strings.HasPrefix(s, "-") && !strings.Contains(s, "=") }

func expandWord(w string, vals map[string]string) (string, bool) {
	var b strings.Builder
	for {
		i := strings.IndexByte(w, '{')
		if i < 0 {
			b.WriteString(w)
			return b.String(), true
		}
		j := strings.IndexByte(w[i:], '}')
		if j < 0 {
			b.WriteString(w)
			return b.String(), true
		}
		key := w[i+1 : i+j]
		v, known := vals[key]
		if !known {
			// Not a placeholder (e.g. a JSON argument): keep it verbatim.
			b.WriteString(w[:i+j+1])
			w = w[i+j+1:]
			continue
		}
		if v == "" {
			return "", false
		}
		b.WriteString(w[:i])
		b.WriteString(v)
		w = w[i+j+1:]
	}
}

// SplitArgs splits a command line on whitespace, honouring single and double
// quotes (no escapes inside single quotes, \" and \\ inside double quotes).
func SplitArgs(s string) []string {
	var out []string
	var cur strings.Builder
	inWord := false
	var quote rune
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case quote == '\'':
			if r == '\'' {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case quote == '"':
			if r == '"' {
				quote = 0
			} else if r == '\\' && i+1 < len(rs) && (rs[i+1] == '"' || rs[i+1] == '\\') {
				i++
				cur.WriteRune(rs[i])
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
			inWord = true
		case unicode.IsSpace(r):
			if inWord {
				out = append(out, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	if inWord {
		out = append(out, cur.String())
	}
	return out
}

// EnvList renders vars as sorted KEY=VALUE entries.
func EnvList(vars map[string]string) []string {
	out := make([]string, 0, len(vars))
	for k, v := range vars {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}
