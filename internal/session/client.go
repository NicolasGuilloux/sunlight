package session

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"
)

// Client is the runner side of the control socket (`sunlight launch` and
// `sunlight stop`).
type Client struct {
	Socket string
	Log    *slog.Logger
}

func (c Client) dial(ctx context.Context) (*conn, error) {
	var d net.Dialer
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	nc, err := d.DialContext(dctx, "unix", c.Socket)
	if err != nil {
		return nil, fmt.Errorf("cannot reach the sunlight server on %s: %w", c.Socket, err)
	}
	return newConn(nc), nil
}

func remote(m Message) error {
	if m.Type == MsgError {
		return &RemoteError{Code: m.Code, Message: m.Error}
	}
	return fmt.Errorf("unexpected reply %q", m.Type)
}

// Wrapper asks the server for the command the game providerID/id runs
// inside (LaunchPlan.Wrapper of its live session); nil when it has none.
func (c Client) Wrapper(ctx context.Context, providerID, id string) ([]string, error) {
	cn, err := c.dial(ctx)
	if err != nil {
		return nil, err
	}
	defer cn.Close()
	if d, ok := ctx.Deadline(); ok {
		cn.c.SetDeadline(d)
	}
	if err := cn.send(Message{Type: MsgWrapper, Provider: providerID, ID: id}); err != nil {
		return nil, err
	}
	m, err := cn.recv()
	if err != nil {
		return nil, fmt.Errorf("no answer from the sunlight server: %w", err)
	}
	if m.Type != MsgOK {
		return nil, remote(m)
	}
	return m.Command, nil
}

// Launch asks the server for the plan of providerID/id (both empty: the
// launch queued from Moonshine), runs it and reports to the server. It
// returns when the game has ended. Cancelling ctx (Sunshine terminating the
// runner) stops the game first. vars are the SUNSHINE_* variables.
func (c Client) Launch(ctx context.Context, providerID, id string, vars map[string]string, r *Runner) (Result, error) {
	log := c.Log
	if log == nil {
		log = slog.Default()
	}
	cn, err := c.dial(ctx)
	if err != nil {
		return Result{}, err
	}
	defer cn.Close()
	if err := cn.send(Message{Type: MsgLaunch, Provider: providerID, ID: id, Env: vars}); err != nil {
		return Result{}, err
	}
	cn.c.SetReadDeadline(time.Now().Add(30 * time.Second))
	reply, err := cn.recv()
	cn.c.SetReadDeadline(time.Time{})
	if err != nil {
		return Result{}, fmt.Errorf("no answer from the sunlight server: %w", err)
	}
	if reply.Type != MsgPlan || reply.Plan == nil {
		return Result{}, remote(reply)
	}
	plan := *reply.Plan
	log.Info("launching", "provider", plan.Provider, "id", plan.GameID, "name", plan.Name, "command", plan.Command)

	stop := make(chan struct{})
	var once sync.Once
	closeStop := func() { once.Do(func() { close(stop) }) }
	ended := make(chan struct{})
	defer close(ended)
	go func() {
		select {
		case <-ctx.Done():
			log.Info("terminated by Sunshine, stopping the game")
			closeStop()
		case <-ended:
		}
	}()
	// Server messages: stop requests. A lost server does not stop the game.
	go func() {
		for {
			m, err := cn.recv()
			if err != nil {
				select {
				case <-ended:
				default:
					log.Warn("lost the sunlight server connection; the game keeps running", "err", err)
				}
				return
			}
			if m.Type == MsgStop {
				log.Info("stop requested by the server")
				closeStop()
			}
		}
	}()

	r.attention = func(code, detail string) {
		if err := cn.send(Message{Type: MsgAttention, Code: code, Detail: detail, Session: reply.Session}); err != nil {
			log.Debug("report attention", "err", err)
		}
	}
	if reply.HideCursorMS > 0 {
		r.HideIdleCursor = time.Duration(reply.HideCursorMS) * time.Millisecond
	}
	res, runErr := r.RunReady(plan, func(pid int) {
		if err := cn.send(Message{Type: MsgStarted, PID: pid, Session: reply.Session}); err != nil {
			log.Warn("report start", "err", err)
		}
	}, func(reason string, d Detection) {
		if err := cn.send(Message{Type: MsgReady, Reason: reason, Detection: &d, Session: reply.Session}); err != nil {
			log.Debug("report ready", "err", err)
		}
	}, time.Duration(reply.ReadyTimeoutMS)*time.Millisecond, stop)
	end := Message{Type: MsgEnded, Session: reply.Session, Reason: res.Reason, ExitCode: res.ExitCode}
	if runErr != nil {
		end.Reason, end.Error = "failed", runErr.Error()
		end.Code, end.Detail = endCode(runErr)
	}
	if err := cn.send(end); err != nil {
		log.Debug("report end", "err", err)
	}
	return res, runErr
}

// Stop asks the server to stop providerID/id (empty: every session). Sessions
// whose runner is gone come back as plans and are stopped here, which works
// because `sunlight stop` runs where the game runs. It returns how many games
// were stopped; ErrNotRunning when there was nothing to stop.
func (c Client) Stop(ctx context.Context, providerID, id string, r *Runner) (int, error) {
	cn, err := c.dial(ctx)
	if err != nil {
		return 0, err
	}
	defer cn.Close()
	if err := cn.send(Message{Type: MsgStop, Provider: providerID, ID: id}); err != nil {
		return 0, err
	}
	for {
		cn.c.SetReadDeadline(time.Now().Add(2 * time.Minute))
		m, err := cn.recv()
		if err != nil {
			return 0, fmt.Errorf("no answer from the sunlight server: %w", err)
		}
		switch m.Type {
		case MsgOK:
			return m.Stopped, nil
		case MsgPlan:
			reply := Message{Type: MsgStopped, Session: m.Session}
			if m.Plan != nil {
				found, err := r.Stop(*m.Plan)
				reply.Found = found
				if err != nil {
					reply.Error = err.Error()
				}
			}
			if err := cn.send(reply); err != nil {
				return 0, err
			}
		default:
			err := remote(m)
			if errors.Is(err, ErrNotRunning) {
				return 0, ErrNotRunning
			}
			return 0, err
		}
	}
}
