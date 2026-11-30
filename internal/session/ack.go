package session

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/i18n"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// Error codes of a failed game (Session.ErrorCode, MsgEnded Code). They
// stay the same in every language; Session.Error is rendered from them.
const (
	// CodeSteamNoResponse: the Steam client logged nothing about the launch
	// command in Watch.AckTimeout (it stopped handling commands).
	CodeSteamNoResponse = "steam_not_responding"
	// CodeSteamLoggedOff: same, and the client's connection log ends logged
	// off (seen on Mewenn after an interrupted `steam -shutdown`).
	CodeSteamLoggedOff = "steam_logged_off"
	// CodeStartTimeout: the game processes never appeared (ErrStartTimeout).
	CodeStartTimeout = "start_timeout"
)

// ErrNotAcknowledged means the Steam client did not take the launch
// command (AckError gives the reason).
var ErrNotAcknowledged = errors.New("steam did not start the game")

// AckError is ErrNotAcknowledged with its reason, CodeSteamNoResponse or
// CodeSteamLoggedOff.
type AckError struct {
	Code    string
	Timeout time.Duration
}

func (e *AckError) Error() string {
	if e.Code == CodeSteamLoggedOff {
		return fmt.Sprintf("%v: the Steam client is logged off and did not take the command in %s", ErrNotAcknowledged, e.Timeout)
	}
	return fmt.Sprintf("%v: the Steam client did not take the command in %s", ErrNotAcknowledged, e.Timeout)
}

func (e *AckError) Unwrap() error { return ErrNotAcknowledged }

// endCode is the error code reported for a runner error, "" when none fits.
func endCode(err error) string {
	var ae *AckError
	switch {
	case errors.As(err, &ae):
		return ae.Code
	case errors.Is(err, ErrStartTimeout):
		return CodeStartTimeout
	}
	return ""
}

// ErrorText is the message of an error code in every language, zero for
// an unknown code (the raw error is kept then).
func ErrorText(code string) i18n.Text {
	switch code {
	case CodeSteamNoResponse:
		return i18n.New(i18n.LaunchSteamNoResponse)
	case CodeSteamLoggedOff:
		return i18n.New(i18n.LaunchSteamLoggedOff)
	case CodeStartTimeout:
		return i18n.New(i18n.LaunchStartTimeout)
	}
	return i18n.Text{}
}

// Localized returns s with Error in lang when its ErrorCode has a message.
func (s Session) Localized(lang string) Session {
	if t := ErrorText(s.ErrorCode); !t.IsZero() {
		s.Error = t.String(lang)
	}
	return s
}

// ackWatch follows the Steam console log for a sign that the client took
// the launch command.
type ackWatch struct {
	path    string
	off     int64
	partial []byte // last line, not complete yet
	marks   [][]byte
}

// newAckWatch starts following w.AckLog from its current end. nil when the
// check is off or the log cannot be read (no check then).
func newAckWatch(w provider.Watch) *ackWatch {
	if w.AckLog == "" || w.AckTimeout <= 0 {
		return nil
	}
	fi, err := os.Stat(w.AckLog)
	if err != nil {
		return nil
	}
	a := &ackWatch{path: w.AckLog, off: fi.Size(), marks: [][]byte{[]byte("ExecuteSteamURL")}}
	if w.SteamAppID != 0 {
		id := strconv.FormatUint(uint64(w.SteamAppID), 10)
		// GameAction [AppID 1030300, ActionID 1] : LaunchApp...
		// Game process added : AppID 1030300 "..."
		a.marks = append(a.marks, []byte("[AppID "+id+","), []byte("AppID "+id+" "))
	}
	return a
}

// seen reads what the log got since the last call and reports whether a
// complete line shows the client handling a launch.
func (a *ackWatch) seen() bool {
	f, err := os.Open(a.path)
	if err != nil {
		return false
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.Size() < a.off {
		a.off, a.partial = 0, nil // new log: the client restarted
	}
	if _, err := f.Seek(a.off, io.SeekStart); err != nil {
		return false
	}
	b, err := io.ReadAll(io.LimitReader(f, 4<<20))
	if err != nil || len(b) == 0 {
		return false
	}
	a.off += int64(len(b))
	data := append(a.partial, b...)
	end := bytes.LastIndexByte(data, '\n')
	if end < 0 {
		a.partial = data
		return false
	}
	a.partial = append([]byte(nil), data[end+1:]...)
	for _, line := range bytes.Split(data[:end], []byte{'\n'}) {
		for _, m := range a.marks {
			if bytes.Contains(line, m) {
				return true
			}
		}
	}
	return false
}

// steamLoggedOff reports whether the Steam connection log ends logged off:
// its last line with a state ("[Logged On, ...]", "[Logged Off, ...]") says
// Logged Off. False when the log cannot be read.
func steamLoggedOff(path string) bool {
	if path == "" {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	// The state lines are frequent: the end of the file is enough.
	if fi, err := f.Stat(); err == nil && fi.Size() > 256<<10 {
		f.Seek(-256<<10, io.SeekEnd)
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return false
	}
	on, off := bytes.LastIndex(b, []byte("] [Logged On,")), bytes.LastIndex(b, []byte("] [Logged Off,"))
	return off > on
}
