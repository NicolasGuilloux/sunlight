// Package session launches and stops games.
//
// Sunshine starts a stream by running the command of an app. For Sunlight
// games that command is `sunlight launch [<provider> <id>]`, which runs where
// Sunshine runs (inside steam-headless, next to the display) while the
// Sunlight server may live in a sidecar container. So the work is split:
//
//   - the server (Manager) owns the providers. Over a local control socket it
//     turns a launch request into a provider.LaunchPlan, tracks the session,
//     and relays stop requests from the API;
//   - the runner (`sunlight launch`) executes the plan, stays alive as long as
//     the game runs (so Sunshine ends the stream when the game exits), and
//     stops the game when Sunshine terminates it, when the server asks, or
//     when `sunlight stop` runs (Sunshine's undo command).
//
// The control protocol is JSON lines over a Unix socket (AF_UNIX also works on
// Windows 10 and later). Access is controlled by the socket file permissions,
// like the agent socket.
package session

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// Message types.
const (
	// runner -> server
	MsgLaunch  = "launch"  // provider+id, or none to take the pending launch; env: SUNSHINE_* vars
	MsgStarted = "started" // pid
	MsgEnded   = "ended"   // reason, exit_code, error
	MsgReady   = "ready"   // reason (Ready* constants), detection
	// MsgAttention: the launch waits for an answer on the PC (code, detail),
	// or no longer does (no code).
	MsgAttention = "attention"
	// `sunlight stop` -> server
	MsgStop    = "stop"    // provider+id, or none for every session; also server -> runner
	MsgStopped = "stopped" // after a local stop of an orphaned session; found
	// `sunlight steam-launch-shell` -> server: provider+id; the answer (ok)
	// holds the wrapper of the game's live session in command, if any
	MsgWrapper = "wrapper"
	// server -> client
	MsgPlan  = "plan"  // plan (+ session id, ready_timeout_ms)
	MsgOK    = "ok"    // request done
	MsgError = "error" // code, error
)

// Message is one line of the control protocol.
type Message struct {
	Type     string               `json:"type"`
	Provider string               `json:"provider,omitempty"`
	ID       string               `json:"id,omitempty"`
	Env      map[string]string    `json:"env,omitempty"`
	Plan     *provider.LaunchPlan `json:"plan,omitempty"`
	Command  []string             `json:"command,omitempty"`
	Session  string               `json:"session,omitempty"`
	PID      int                  `json:"pid,omitempty"`
	Reason   string               `json:"reason,omitempty"`
	ExitCode int                  `json:"exit_code,omitempty"`
	Found    bool                 `json:"found,omitempty"`
	Stopped  int                  `json:"stopped,omitempty"`
	Code     string               `json:"code,omitempty"`
	Detail   string               `json:"detail,omitempty"` // of Code: Steam's task for steam_waiting_user
	Error    string               `json:"error,omitempty"`
	// ReadyTimeoutMS is the server's --ready-timeout, sent with the plan.
	ReadyTimeoutMS int64 `json:"ready_timeout_ms,omitempty"`
	// HideCursorMS is the server's --hide-idle-cursor, sent with the plan.
	HideCursorMS int64 `json:"hide_cursor_ms,omitempty"`
	// Detection is what the ready probes saw (MsgReady).
	Detection *Detection `json:"detection,omitempty"`
}

// Error codes.
const (
	CodeNotRunning    = "not_running"
	CodeNoPending     = "no_pending_launch"
	CodeNotFound      = "not_found"
	CodeNotInstalled  = "not_installed"
	CodeNotSupported  = "not_supported"
	CodeUnknown       = "unknown_provider"
	CodeBusy          = "busy"
	CodeBadRequest    = "bad_request"
	CodeInternalError = "internal"
)

// conn serializes writes on a control connection.
type conn struct {
	c   net.Conn
	r   *bufio.Reader
	wmu sync.Mutex
}

func newConn(c net.Conn) *conn { return &conn{c: c, r: bufio.NewReader(c)} }

func (c *conn) send(m Message) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	c.c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err = c.c.Write(append(b, '\n'))
	return err
}

func (c *conn) recv() (Message, error) {
	line, err := c.r.ReadBytes('\n')
	if err != nil {
		return Message{}, err
	}
	var m Message
	if err := json.Unmarshal(line, &m); err != nil {
		return Message{}, fmt.Errorf("bad control message: %w", err)
	}
	return m, nil
}

func (c *conn) Close() error { return c.c.Close() }

// Listen opens the control socket. A stale socket file is replaced; a socket
// another live server answers on is an error.
func Listen(path string) (net.Listener, error) {
	// sun_path is 108 bytes on Linux, 104 on macOS.
	if len(path) > 100 {
		return nil, fmt.Errorf("control socket path %s is %d bytes, Unix sockets allow about 100: choose a shorter --control-socket", path, len(path))
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(path); err == nil {
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			c.Close()
			return nil, fmt.Errorf("control socket %s is in use by another sunlight server", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS != "windows" {
		// Group-writable so the runner (same uid or gid) can connect.
		_ = os.Chmod(path, 0o660)
	}
	return ln, nil
}

// Typed error so the CLI can tell "nothing to stop" from a failure.
var ErrNotRunning = errors.New("no game running")

// RemoteError is an error reported by the server.
type RemoteError struct{ Code, Message string }

func (e *RemoteError) Error() string { return e.Message }

// Is maps codes to the shared errors.
func (e *RemoteError) Is(target error) bool {
	switch e.Code {
	case CodeNotRunning:
		return target == ErrNotRunning || target == provider.ErrNotRunning
	case CodeNotFound:
		return target == provider.ErrNotFound
	case CodeNotInstalled:
		return target == provider.ErrNotInstalled
	case CodeNotSupported:
		return target == provider.ErrNotSupported
	case CodeUnknown:
		return target == provider.ErrUnknownProvider
	case CodeBusy:
		return target == provider.ErrBusy
	}
	return false
}

func errorCode(err error) string {
	switch {
	case errors.Is(err, provider.ErrNotRunning), errors.Is(err, ErrNotRunning):
		return CodeNotRunning
	case errors.Is(err, errNoPending):
		return CodeNoPending
	case errors.Is(err, provider.ErrNotFound):
		return CodeNotFound
	case errors.Is(err, provider.ErrNotInstalled):
		return CodeNotInstalled
	case errors.Is(err, provider.ErrNotSupported):
		return CodeNotSupported
	case errors.Is(err, provider.ErrUnknownProvider):
		return CodeUnknown
	case errors.Is(err, provider.ErrBusy):
		return CodeBusy
	case errors.Is(err, provider.ErrInvalidID):
		return CodeBadRequest
	}
	return CodeInternalError
}
