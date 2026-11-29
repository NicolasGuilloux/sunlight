package main

import (
	"fmt"

	"github.com/NicolasGuilloux/sunlight/internal/session"
	"github.com/NicolasGuilloux/sunlight/internal/sunshine"
)

// steamBusy tells the Steam provider when its client must not restart (to
// pick up an install into a chosen library): during a game session, while
// a launch waits for Sunshine, and while any Moonlight client streams from
// Sunshine (also streams Sunlight did not start). stream is nil without
// Sunshine.
func steamBusy(m *session.Manager, stream *sunshine.StreamWatch) func() string {
	return func() string {
		for _, s := range m.Sessions() {
			if s.EndedAt == nil {
				return fmt.Sprintf("%s is running", s.Name)
			}
		}
		if p, ok := m.PendingLaunch(); ok {
			return fmt.Sprintf("%s is about to start", p.Name)
		}
		if stream != nil {
			if busy, why := stream.Streaming(); busy {
				return why
			}
		}
		return ""
	}
}
