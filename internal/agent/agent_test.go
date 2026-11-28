package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAgentRoundTrip(t *testing.T) {
	// Unix socket paths are limited to ~104 bytes on macOS; t.TempDir() can be longer.
	dir, err := os.MkdirTemp("", "sl")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "a.sock")

	var mu sync.Mutex
	var opened []string
	srv := &Server{
		Socket: sock,
		Allow: func(uri string) error {
			if !strings.HasPrefix(uri, "steam://install/") {
				return errors.New("forbidden")
			}
			return nil
		},
		Open: func(ctx context.Context, uri string) error {
			mu.Lock()
			defer mu.Unlock()
			opened = append(opened, uri)
			return nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.ListenAndServe(ctx) }()
	for i := 0; i < 100; i++ {
		if _, err := os.Stat(sock); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	c := Client{Socket: sock, Timeout: 2 * time.Second}
	if err := c.Open(context.Background(), "steam://install/570"); err != nil {
		t.Fatal(err)
	}
	if err := c.Open(context.Background(), "steam://rungameid/570"); err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Errorf("expected forbidden, got %v", err)
	}
	mu.Lock()
	if len(opened) != 1 || opened[0] != "steam://install/570" {
		t.Errorf("opened = %v", opened)
	}
	mu.Unlock()

	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := c.Open(context.Background(), "steam://install/570"); err == nil {
		t.Error("expected error after shutdown")
	}
}
