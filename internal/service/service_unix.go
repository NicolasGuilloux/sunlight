//go:build !windows

package service

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

func run(_ string, fn RunFunc) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return fn(ctx)
}
