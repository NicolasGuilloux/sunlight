package session

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

func fakeProc(t *testing.T, pid, ppid int, comm string, cmdline []string, environ []string) {
	t.Helper()
	dir := filepath.Join(procRoot, strconv.Itoa(pid))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	join := func(xs []string) []byte {
		var b []byte
		for _, x := range xs {
			b = append(append(b, x...), 0)
		}
		return b
	}
	stat := strconv.Itoa(pid) + " (" + comm + ") S " + strconv.Itoa(ppid) + " 1 1 0 -1"
	os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o644)
	os.WriteFile(filepath.Join(dir, "cmdline"), join(cmdline), 0o644)
	os.WriteFile(filepath.Join(dir, "environ"), join(environ), 0o644)
}

func TestLinuxFinder(t *testing.T) {
	old := procRoot
	procRoot = t.TempDir()
	t.Cleanup(func() { procRoot = old })

	fakeProc(t, 100, 1, "steam", []string{"/home/default/.local/share/Steam/ubuntu12_32/steam"}, nil)
	// reaper for 570 and its tree (Proton).
	fakeProc(t, 200, 100, "reaper", []string{"reaper", "SteamLaunch", "AppId=570", "--", "/proton", "waitforexitandrun", "dota2.exe", "AppId=999"}, nil)
	fakeProc(t, 201, 200, "pv-adverb", []string{"pv-adverb"}, nil)
	fakeProc(t, 202, 201, "dota2.exe (wine)", []string{"dota2.exe"}, nil)
	// A process outside the tree that carries the app id in its environment.
	fakeProc(t, 300, 1, "helper", []string{"helper"}, []string{"HOME=/home/default", "SteamAppId=570"})
	// Another game: AppId=999 appears only after "--", in 200's game arguments.
	fakeProc(t, 400, 100, "reaper", []string{"reaper", "SteamLaunch", "AppId=620", "--", "portal2"}, nil)
	os.MkdirAll(filepath.Join(procRoot, "self"), 0o755) // non-numeric entries are skipped

	f := platformFinder{}
	alive, pids, err := f.find(provider.Watch{Kind: provider.WatchSteam, SteamAppID: 570})
	if err != nil || !alive {
		t.Fatalf("find: %v %v", alive, err)
	}
	if want := []int{200, 201, 202, 300}; !reflect.DeepEqual(pids, want) {
		t.Errorf("pids %v, want %v", pids, want)
	}
	if alive, _, _ := f.find(provider.Watch{Kind: provider.WatchSteam, SteamAppID: 999}); alive {
		t.Error("matched AppId found in the game's own arguments")
	}
	if alive, pids, _ := f.find(provider.Watch{Kind: provider.WatchSteam, SteamAppID: 620}); !alive || !reflect.DeepEqual(pids, []int{400}) {
		t.Errorf("620: %v %v", alive, pids)
	}
	if _, _, err := f.find(provider.Watch{Kind: provider.WatchProcess}); err == nil {
		t.Error("process watch should not use the finder")
	}
}

func TestReadPPIDWithParensInComm(t *testing.T) {
	p := filepath.Join(t.TempDir(), "stat")
	os.WriteFile(p, []byte("42 (weird) name)) R 7 42 42 0"), 0o644)
	if got := readPPID(p); got != 7 {
		t.Fatalf("ppid %d", got)
	}
}

func TestProcessTree(t *testing.T) {
	old := procRoot
	procRoot = t.TempDir()
	t.Cleanup(func() { procRoot = old })
	stat := func(pid, ppid, pgrp int) {
		dir := filepath.Join(procRoot, strconv.Itoa(pid))
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(dir, "stat"),
			[]byte(strconv.Itoa(pid)+" (a (b) c) S "+strconv.Itoa(ppid)+" "+strconv.Itoa(pgrp)+" 1 0 -1"), 0o644)
	}
	stat(1, 0, 1)
	stat(500, 1, 500)   // the game, leading its group
	stat(501, 500, 500) // AppImage runtime
	stat(502, 501, 500) // emulator
	stat(503, 502, 503) // child in a group of its own, still a descendant
	stat(510, 1, 500)   // daemonized: reparented to init, same group
	stat(600, 1, 600)   // unrelated
	if got, want := processTree(500), []int{500, 501, 502, 503, 510}; !reflect.DeepEqual(got, want) {
		t.Errorf("tree %v, want %v", got, want)
	}
}
