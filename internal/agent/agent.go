// Package agent lets a Sunlight instance running outside the Steam
// environment (a sidecar container) ask a tiny helper running next to the
// Steam client (inside the steam-headless container) to open steam:// URIs.
//
// The protocol is one JSON request and one JSON response per connection on a
// Unix socket placed in a volume shared by both containers. Access control is
// the socket's file permissions. The helper only accepts URIs approved by its
// Allow function and never runs commands received over the socket.
package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"time"
)

type request struct {
	URI string `json:"uri"`
}

type response struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// Server is the helper side.
type Server struct {
	Socket string
	// Open performs the action (typically runs `steam <uri>`).
	Open func(ctx context.Context, uri string) error
	// Allow validates a URI before Open; required.
	Allow func(uri string) error
	Log   *slog.Logger
}

// ListenAndServe serves until ctx is cancelled.
func (s *Server) ListenAndServe(ctx context.Context) error {
	if s.Allow == nil || s.Open == nil {
		return errors.New("agent: Allow and Open are required")
	}
	log := s.Log
	if log == nil {
		log = slog.Default()
	}
	if fi, err := os.Lstat(s.Socket); err == nil && fi.Mode()&os.ModeSocket != 0 {
		os.Remove(s.Socket) // stale socket from a previous run
	}
	ln, err := net.Listen("unix", s.Socket)
	if err != nil {
		return err
	}
	defer os.Remove(s.Socket)
	// Group-writable so the sidecar user (same uid or same gid) can connect.
	if err := os.Chmod(s.Socket, 0o660); err != nil {
		log.Warn("agent: chmod socket", "err", err)
	}
	go func() { <-ctx.Done(); ln.Close() }()
	log.Info("agent listening", "socket", s.Socket)
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go s.handle(ctx, conn, log)
	}
}

func (s *Server) handle(ctx context.Context, conn net.Conn, log *slog.Logger) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(30 * time.Second))
	var req request
	resp := response{OK: true}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err == nil {
		err = json.Unmarshal(line, &req)
	}
	if err == nil {
		err = s.Allow(req.URI)
	}
	if err == nil {
		log.Info("agent: opening", "uri", req.URI)
		err = s.Open(ctx, req.URI)
	}
	if err != nil {
		log.Warn("agent: request failed", "uri", req.URI, "err", err)
		resp = response{Error: err.Error()}
	}
	b, _ := json.Marshal(resp)
	conn.Write(append(b, '\n'))
}

// Client is the sidecar side.
type Client struct {
	Socket  string
	Timeout time.Duration
}

// Open asks the helper to open uri.
func (c Client) Open(ctx context.Context, uri string) error {
	timeout := c.Timeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.Socket)
	if err != nil {
		return fmt.Errorf("agent: %w", err)
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}
	b, _ := json.Marshal(request{URI: uri})
	if _, err := conn.Write(append(b, '\n')); err != nil {
		return fmt.Errorf("agent: %w", err)
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		return fmt.Errorf("agent: no response: %w", err)
	}
	var resp response
	if err := json.Unmarshal(line, &resp); err != nil {
		return fmt.Errorf("agent: bad response: %w", err)
	}
	if !resp.OK {
		return fmt.Errorf("agent: %s", resp.Error)
	}
	return nil
}
