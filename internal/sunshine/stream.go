package sunshine

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Is a Moonlight client streaming from Sunshine right now? Sunlight asks
// before disruptive actions (restarting the Steam client), also for streams
// it did not start (an app defined in Sunshine, the desktop, Big Picture).
//
// Signals, most reliable first:
//
//  1. Sockets. Sunshine binds its video, control (ENet) and audio UDP ports
//     (base+9, +10, +11: 47998-48000 by default) when the first stream
//     starts and closes them when the last one ends; while idle it only
//     listens on TCP (HTTPS base-5, HTTP base, RTSP base+21). An
//     established RTSP connection is a client starting a stream. This is
//     trusted only when Sunshine's TCP listeners are visible too, i.e. we
//     share its network namespace.
//  2. Its log (log_path, default sunshine.log in the config directory,
//     rewritten at each Sunshine start): "New streaming session started" /
//     "CLIENT CONNECTED" after the last "Session ended" / "CLIENT
//     DISCONNECTED" / "Ping Timeout".
//  3. Neither readable while Sunshine is installed: assume a stream.

// DefaultPort is Sunshine's base port (`port` in sunshine.conf).
const DefaultPort = 47989

// StreamWatch checks Sunshine's streams. ConfigDir and ConfigFile come
// from Locate.
type StreamWatch struct {
	ConfigDir  string
	ConfigFile string
}

// Port offsets from the base port.
const (
	offHTTPS   = -5
	offVideo   = 9
	offControl = 10
	offAudio   = 11
	offRTSP    = 21
)

// socketTable is the local sockets: UDP ports bound, TCP ports listening
// and TCP ports with an established connection.
type socketTable struct {
	udp, listen, established map[int]bool
}

// readSockets lists the sockets visible to this process (platform code).
var readSockets = platformSockets

// Streaming reports whether a client streams (or may: when Sunshine's
// state cannot be read), with the reason.
func (w StreamWatch) Streaming() (bool, string) {
	conf := map[string]string{}
	if w.ConfigFile != "" {
		if b, err := os.ReadFile(w.ConfigFile); err == nil {
			conf = ParseConfig(b)
		}
	}
	base := DefaultPort
	if v, err := strconv.Atoi(strings.TrimSpace(conf["port"])); err == nil && v > 5 && v < 65535-21 {
		base = v
	}
	sockErr := errors.New("no socket table")
	if t, err := readSockets(); err == nil {
		switch {
		case !t.listen[base+offHTTPS] && !t.listen[base] && !t.listen[base+offRTSP]:
			sockErr = fmt.Errorf("Sunshine's ports (%d, %d, %d) are not visible from here", base+offHTTPS, base, base+offRTSP)
		case t.udp[base+offVideo] || t.udp[base+offControl] || t.udp[base+offAudio]:
			return true, "a Moonlight client is streaming from Sunshine"
		case t.established[base+offRTSP]:
			return true, "a Moonlight client is starting a stream from Sunshine"
		default:
			return false, ""
		}
	} else {
		sockErr = err
	}
	logPath := conf["log_path"]
	if logPath == "" {
		logPath = "sunshine.log"
	}
	if !filepath.IsAbs(logPath) && !isWindowsAbs(logPath) {
		logPath = filepath.Join(w.ConfigDir, logPath)
	}
	if b, err := os.ReadFile(logPath); err == nil {
		if logStreaming(b) {
			return true, "a Moonlight client is streaming from Sunshine (its log)"
		}
		return false, ""
	}
	return true, fmt.Sprintf("cannot tell whether Sunshine is streaming (%v, log unreadable)", sockErr)
}

// logStreaming reads a Sunshine log: does a stream remain after the last
// lines? A stream starts with "New streaming session started [active
// sessions: N]" (and "CLIENT CONNECTED"); it ends with "CLIENT
// DISCONNECTED", "Ping Timeout" or, in some versions, "Session ended"
// (Sunshine on steam-headless, 2026-11, logs no "Session ended").
func logStreaming(log []byte) bool {
	active := 0
	sc := bufio.NewScanner(bytes.NewReader(log))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.Contains(line, "New streaming session started"):
			active++
			if _, after, ok := strings.Cut(line, "active sessions:"); ok {
				if n, err := strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(after), "]"))); err == nil && n > 0 {
					active = n
				}
			}
		case strings.Contains(line, "CLIENT CONNECTED"):
			active = max(active, 1) // logs without session lines
		case strings.Contains(line, "CLIENT DISCONNECTED"), strings.Contains(line, "Ping Timeout"), strings.Contains(line, "Session ended"):
			active = max(0, active-1)
		}
	}
	return active > 0
}
