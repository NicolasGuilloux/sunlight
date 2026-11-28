// Package events is a small in-process pub/sub used to feed the SSE stream.
package events

import (
	"sync"
	"time"
)

// Event types published by stores.
const (
	DownloadProgress   = "download.progress"   // data: catalog.Download
	DownloadState      = "download.state"      // data: StateChange
	InstallRequested   = "install.requested"   // data: catalog.Download
	InstallAttention   = "install.attention"   // data: catalog.Download (store client may wait for a click)
	InstallFinished    = "install.finished"    // data: GameRef
	InstallExpired     = "install.expired"     // data: GameRef (no reaction from the client)
	UninstallRequested = "uninstall.requested" // data: GameRef
	UninstallFinished  = "uninstall.finished"  // data: GameRef
	LibraryChanged     = "library.changed"     // data: GameRef or nil
)

// GameRef identifies a game in event payloads.
type GameRef struct {
	Store string `json:"store"`
	ID    string `json:"id"`
	Name  string `json:"name,omitempty"`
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
