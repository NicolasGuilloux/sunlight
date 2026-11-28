// Package service runs the server until it is asked to stop: Ctrl-C/SIGTERM
// in a terminal or a container, or the Service Control Manager on Windows.
package service

import "context"

// RunFunc is the long-running body; it must return when ctx is cancelled.
type RunFunc func(ctx context.Context) error

// Run executes fn under the platform's stop signals.
func Run(name string, fn RunFunc) error { return run(name, fn) }
