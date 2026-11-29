package main

import (
	"fmt"

	"github.com/NicolasGuilloux/sunlight/internal/session"
)

// steamBusy tells the Steam provider when its client must not restart (to
// pick up an install into a chosen library): during a game session, or
// while a launch waits for Sunshine.
func steamBusy(m *session.Manager) func() string {
	return func() string {
		for _, s := range m.Sessions() {
			if s.EndedAt == nil {
				return fmt.Sprintf("%s is running", s.Name)
			}
		}
		if p, ok := m.PendingLaunch(); ok {
			return fmt.Sprintf("%s is about to start", p.Name)
		}
		return ""
	}
}
