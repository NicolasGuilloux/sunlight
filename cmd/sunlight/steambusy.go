package main

import (
	"github.com/NicolasGuilloux/sunlight/internal/i18n"

	"github.com/NicolasGuilloux/sunlight/internal/session"
	"github.com/NicolasGuilloux/sunlight/internal/sunshine"
)

// steamBusy tells the Steam provider when its client must not restart (to
// pick up an install into a chosen library): during a game session, while
// a launch waits for Sunshine, and while any Moonlight client streams from
// Sunshine (also streams Sunlight did not start). stream is nil without
// Sunshine.
func steamBusy(m *session.Manager, stream *sunshine.StreamWatch) func() i18n.Text {
	sessions := sunlightBusy(m)
	return func() i18n.Text {
		if why := sessions(); !why.IsZero() {
			return why
		}
		if stream != nil {
			if busy, why := stream.Streaming(); busy {
				return why
			}
		}
		return i18n.Text{}
	}
}

// sunlightBusy reports a game session Sunlight runs or a launch waiting for
// Sunshine (also a reason not to restart Sunshine).
func sunlightBusy(m *session.Manager) func() i18n.Text {
	return func() i18n.Text {
		for _, s := range m.Sessions() {
			if s.EndedAt == nil {
				return i18n.New(i18n.BusyGameRunning, s.Name)
			}
		}
		if p, ok := m.PendingLaunch(); ok {
			return i18n.New(i18n.BusyGameStarting, p.Name)
		}
		return i18n.Text{}
	}
}
