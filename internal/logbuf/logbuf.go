// Package logbuf keeps the last log lines in memory, for the web UI.
package logbuf

import (
	"bytes"
	"sync"
)

// Ring is an io.Writer that keeps the last Size lines.
type Ring struct {
	Size int

	mu      sync.Mutex
	lines   []string
	next    int
	full    bool
	partial []byte
}

// Write splits p into lines. slog handlers write one record per call.
func (r *Ring) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Size <= 0 {
		r.Size = 500
	}
	if r.lines == nil {
		r.lines = make([]string, r.Size)
	}
	data := append(r.partial, p...)
	for {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			break
		}
		r.lines[r.next] = string(data[:i])
		r.next = (r.next + 1) % r.Size
		if r.next == 0 {
			r.full = true
		}
		data = data[i+1:]
	}
	r.partial = append([]byte(nil), data...)
	return len(p), nil
}

// Lines returns the kept lines, oldest first.
func (r *Ring) Lines() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lines == nil {
		return []string{}
	}
	if !r.full {
		return append([]string{}, r.lines[:r.next]...)
	}
	return append(append([]string{}, r.lines[r.next:]...), r.lines[:r.next]...)
}
