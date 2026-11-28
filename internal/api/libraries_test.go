package api

import (
	"context"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// diskProvider has two libraries on one disk and one on another.
type diskProvider struct{ emuProvider }

func (diskProvider) ID() string { return "disks" }
func (diskProvider) Install(context.Context, string) (provider.Download, error) {
	return provider.Download{}, nil
}
func (diskProvider) Uninstall(context.Context, string) error { return nil }
func (diskProvider) Downloads() []provider.Download          { return nil }
func (diskProvider) Libraries(context.Context) ([]provider.Library, error) {
	return []provider.Library{
		{Provider: "disks", Path: "/a", TotalBytes: 1000, FreeBytes: 400, UsedBytes: 300, DiskID: "1", Games: 2},
		{Provider: "disks", Path: "/a/b", TotalBytes: 1000, FreeBytes: 400, UsedBytes: 100, DiskID: "1", Games: 1},
		{Provider: "disks", Path: "/c", TotalBytes: 500, FreeBytes: 50, UsedBytes: 450, DiskID: "2", Games: 3},
		{Provider: "disks", Path: "/gone", Error: "no such file"},
	}, nil
}

func TestLibraries(t *testing.T) {
	e := newEnv(t)
	if err := e.server.Providers.Add(diskProvider{}); err != nil {
		t.Fatal(err)
	}
	tok := e.pair(t)
	code, body := e.do(t, "GET", "/v1/libraries", tok, "")
	if code != 200 || len(body["libraries"].([]any)) != 5 { // 1 from the fake Steam store, 4 here
		t.Fatalf("libraries: %d %v", code, body)
	}
	disks := body["disks"].([]any)
	if len(disks) != 2 {
		t.Fatalf("disks %v", disks)
	}
	d1 := disks[0].(map[string]any)
	if d1["id"] != "1" || d1["used_bytes"] != 400.0 || d1["free_bytes"] != 400.0 || len(d1["libraries"].([]any)) != 2 {
		t.Errorf("disk 1 %v", d1)
	}
	if body["total_bytes"] != 1500.0 || body["free_bytes"] != 450.0 || body["used_bytes"] != 850.0 {
		t.Errorf("totals %v", body)
	}
}
