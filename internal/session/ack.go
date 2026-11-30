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
	// CodeSteamWaitingUser: Steam waits for an answer on the PC before it
	// starts the game (an EULA, for example), its task in the detail. Used
	// for Session.AttentionCode while it waits, and for ErrorCode when the
	// start times out on it.
	CodeSteamWaitingUser = "steam_waiting_user"
)

// WaitingError is ErrStartTimeout while Steam waited for an answer on the
// PC (Task: Steam's name for the step, such as ShowEula).
type WaitingError struct {
	Task    string
	Timeout time.Duration
}

func (e *WaitingError) Error() string {
	return fmt.Sprintf("%v: steam waited %s for an answer on the PC (%s)", ErrStartTimeout, e.Timeout, e.Task)
}

func (e *WaitingError) Unwrap() error { return ErrStartTimeout }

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

// endCode is the error code reported for a runner error, and its detail;
// "" when none fits.
func endCode(err error) (code, detail string) {
	var ae *AckError
	var we *WaitingError
	switch {
	case errors.As(err, &ae):
		return ae.Code, ""
	case errors.As(err, &we):
		return CodeSteamWaitingUser, we.Task
	case errors.Is(err, ErrStartTimeout):
		return CodeStartTimeout, ""
	}
	return "", ""
}

// ErrorText is the message of an error code in every language, zero for
// an unknown code (the raw error is kept then). detail is the Steam task
// of CodeSteamWaitingUser.
func ErrorText(code, detail string) i18n.Text {
	switch code {
	case CodeSteamNoResponse:
		return i18n.New(i18n.LaunchSteamNoResponse)
	case CodeSteamLoggedOff:
		return i18n.New(i18n.LaunchSteamLoggedOff)
	case CodeStartTimeout:
		return i18n.New(i18n.LaunchStartTimeout)
	case CodeSteamWaitingUser:
		return i18n.New(i18n.LaunchSteamWaitingUser, waitingText(detail))
	}
	return i18n.Text{}
}

// AttentionText is the message of an attention code, zero when unknown.
func AttentionText(code, detail string) i18n.Text {
	if code == CodeSteamWaitingUser {
		return i18n.New(i18n.LaunchSteamAttention, waitingText(detail))
	}
	return i18n.Text{}
}

// waitingText names what Steam waits for, from its task name.
func waitingText(task string) i18n.Text {
	if task == "ShowEula" {
		return i18n.New(i18n.LaunchWaitEula)
	}
	return i18n.New(i18n.LaunchWaitOther, task)
}

// Localized returns s with Error and Attention in lang when their codes
// have a message.
func (s Session) Localized(lang string) Session {
	if t := ErrorText(s.ErrorCode, s.AttentionDetail); !t.IsZero() {
		s.Error = t.String(lang)
	}
	if t := AttentionText(s.AttentionCode, s.AttentionDetail); !t.IsZero() {
		s.Attention = t.String(lang)
	}
	return s
}

// LocalizedList returns the sessions with their texts in lang.
func LocalizedList(list []Session, lang string) []Session {
	out := make([]Session, len(list))
	for i, s := range list {
		out[i] = s.Localized(lang)
	}
	return out
}

// ackWatch follows the Steam console log: for a sign that the client took
// the launch command (acked), and for the launch waiting for an answer on
// the PC (waiting: Steam's task, such as ShowEula).
type ackWatch struct {
	path    string
	off     int64
	partial []byte // last line, not complete yet
	marks   [][]byte
	app     []byte // "[AppID <id>,": the GameAction lines of the app

	acked        bool
	waiting      string
	waitingSince time.Time
	appSeen      time.Time // last GameAction line of the app

	eula eulaWatch
}

// eulaWatch follows the Steam user's localconfig.vdf for a new accepted
// EULA of the app (Watch.EulaConfig): the client flushes the file when the
// user accepts it.
type eulaWatch struct {
	path  string
	key   []byte // `"<appid>_eula_`
	count int    // keys seen so far
	mod   time.Time
	size  int64
}

// accepted reports whether the file got a new EULA key of the app since
// the last call (or since newAckWatch). It reads the file only when its
// size or time changed.
func (e *eulaWatch) accepted() bool {
	if e.path == "" {
		return false
	}
	fi, err := os.Stat(e.path)
	if err != nil || (fi.ModTime().Equal(e.mod) && fi.Size() == e.size) {
		return false
	}
	e.mod, e.size = fi.ModTime(), fi.Size()
	b, err := os.ReadFile(e.path)
	if err != nil {
		return false
	}
	n := bytes.Count(b, e.key)
	more := n > e.count
	e.count = n
	return more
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
		a.app = []byte("[AppID " + id + ",")
		a.marks = append(a.marks, a.app, []byte("AppID "+id+" "))
		if w.EulaConfig != "" {
			a.eula = eulaWatch{path: w.EulaConfig, key: []byte(`"` + id + `_eula_`)}
			a.eula.accepted() // the keys already there
		}
	}
	return a
}

// seen reads what the log got since the last call and reports whether a
// complete line showed the client handling a launch, now or before.
func (a *ackWatch) seen() bool {
	a.poll(time.Now())
	return a.acked
}

var (
	waitMark     = []byte("LaunchApp waiting for user response to ")
	continueMark = []byte("LaunchApp continues")
	taskMark     = []byte("LaunchApp changed task to")
)

// line takes one complete log line.
func (a *ackWatch) line(line []byte, now time.Time) {
	for _, m := range a.marks {
		if bytes.Contains(line, m) {
			a.acked = true
			break
		}
	}
	if a.app == nil || !bytes.Contains(line, a.app) {
		return
	}
	a.appSeen = now
	// GameAction [AppID 480, ActionID 1] : LaunchApp waiting for user response to ShowEula ""
	if _, rest, ok := bytes.Cut(line, waitMark); ok {
		task := "?"
		if f := bytes.Fields(rest); len(f) > 0 {
			task = string(f[0])
		}
		if task != a.waiting {
			a.waiting, a.waitingSince = task, now
		}
		return
	}
	if bytes.Contains(line, continueMark) || bytes.Contains(line, taskMark) {
		a.waiting = ""
	}
}

// waitingFor is the task Steam has waited on for at least d, else "".
func (a *ackWatch) waitingFor(d time.Duration, now time.Time) string {
	if a.waiting != "" && now.Sub(a.waitingSince) >= d {
		return a.waiting
	}
	return ""
}

// poll reads what the log got since the last call.
func (a *ackWatch) poll(now time.Time) {
	f, err := os.Open(a.path)
	if err != nil {
		return
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.Size() < a.off {
		a.off, a.partial = 0, nil // new log: the client restarted
	}
	if _, err := f.Seek(a.off, io.SeekStart); err != nil {
		return
	}
	b, err := io.ReadAll(io.LimitReader(f, 4<<20))
	if err != nil || len(b) == 0 {
		return
	}
	a.off += int64(len(b))
	data := append(a.partial, b...)
	end := bytes.LastIndexByte(data, '\n')
	if end < 0 {
		a.partial = data
		return
	}
	a.partial = append([]byte(nil), data[end+1:]...)
	for _, line := range bytes.Split(data[:end], []byte{'\n'}) {
		a.line(line, now)
	}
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
