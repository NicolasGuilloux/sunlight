// Package events is a small in-process pub/sub used to feed the SSE stream.
package events

import (
	"sync"
	"time"
)

// Event types published by providers and the session manager.
const (
	DownloadProgress   = "download.progress"     // data: provider.Download
	DownloadState      = "download.state"        // data: StateChange
	InstallRequested   = "install.requested"     // data: provider.Download
	InstallAttention   = "install.attention"     // data: provider.Download (store client may wait for a click)
	InstallFinished    = "install.finished"      // data: GameRef
	InstallExpired     = "install.expired"       // data: GameRef (no reaction from the client)
	InstallCancelled   = "install.cancelled"     // data: GameRef (cancelled through the API)
	UninstallRequested = "uninstall.requested"   // data: GameRef
	UninstallFinished  = "uninstall.finished"    // data: GameRef
	LibraryChanged     = "library.changed"       // data: GameRef or nil
	ArtworkUpdated     = "artwork.updated"       // data: artwork.ArtworkEvent (SteamGridDB lookup finished)
	MetadataUpdated    = "metadata.updated"      // data: GameRef (categories and tags of a game changed)
	PairingRequested   = "pairing.requested"     // data: {id, name, expires_at} (approve in the web UI or with sunlight pair approve)
	LaunchRequested    = "game.launch_requested" // data: session.Pending (waiting for Sunshine to run `sunlight launch`)
	LaunchCancelled    = "game.launch_cancelled" // data: session.Pending (the client gave up before the stream started)
	GameStarting       = "game.starting"         // data: session.Session
	GameStarted        = "game.started"          // data: session.Session
	GameStopping       = "game.stopping"         // data: session.Session
	GameStopped        = "game.stopped"          // data: session.Session (with end reason)
	GameReady          = "game.ready"            // data: session.ReadyEvent (the game is on screen: session + reason)
	GameAttention      = "game.attention"        // data: session.Session (attention_code/attention set: the launch waits for an answer on the PC; cleared: it no longer does)
	MarksUpdated       = "marks.updated"         // data: api.MarksChange (favorite or hidden changed)
	ActivityUpdated    = "activity.updated"      // data: activity.Change (a finished session was added to the play history)
	PromptCreated      = "prompt.created"        // data: prompt.Created {prompt} (a provider asks the user a question)
	PromptClosed       = "prompt.closed"         // data: prompt.Closed {id, state, answer?}
	SunshineStatus     = "sunshine.status"       // data: sunshine.Status {state, reason, reason_code, can_restart, ...} (on every change)
	SunshineRestarted  = "sunshine.restarted"    // data: sunshine.Restarted {ok, error?} (a restart asked through the API ended)
)

// GameRef identifies a game in event payloads.
type GameRef struct {
	Provider string `json:"provider"`
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	// Dependency and DependencyOf: see provider.Download (a runtime the
	// store client installs for another game).
	Dependency   bool   `json:"dependency,omitempty"`
	DependencyOf string `json:"dependency_of,omitempty"`
}

// StateChange is the payload of DownloadState.
type StateChange struct {
	GameRef
	From string `json:"from"`
	To   string `json:"to"`
}

// Event is a published message.
type Event struct {
	ID   uint64    `json:"id"`
	Type string    `json:"type"`
	Time time.Time `json:"time"`
	Data any       `json:"data,omitempty"`
}

// Broker fans events out to subscribers. Slow subscribers lose events rather
// than blocking publishers.
type Broker struct {
	mu     sync.Mutex
	nextID uint64
	subs   map[chan Event]struct{}
}

// NewBroker returns an empty broker.
func NewBroker() *Broker { return &Broker{subs: map[chan Event]struct{}{}} }

// Publish sends an event to every subscriber. A nil broker is a no-op.
func (b *Broker) Publish(typ string, data any) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextID++
	ev := Event{ID: b.nextID, Type: typ, Time: time.Now().UTC(), Data: data}
	for ch := range b.subs {
		select {
		case ch <- ev:
		default: // subscriber is full, drop
		}
	}
}

// Subscribe returns a channel of events and a function to unsubscribe.
func (b *Broker) Subscribe(buffer int) (<-chan Event, func()) {
	ch := make(chan Event, buffer)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			b.mu.Lock()
			delete(b.subs, ch)
			close(ch)
			b.mu.Unlock()
		})
	}
}

// Subscribers returns the number of active subscribers.
func (b *Broker) Subscribers() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs)
}
