package session

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// platformFinder follows Steam games on Windows: the client sets
// HKCU\Software\Valve\Steam\Apps\<appid>\Running to 1 while a game runs, and
// the game processes are those whose executable lives in the install folder.
type platformFinder struct{}

func (platformFinder) find(w provider.Watch) (bool, []int, error) {
	if w.Kind != provider.WatchSteam || w.SteamAppID == 0 {
		return false, nil, fmt.Errorf("unsupported watch %q", w.Kind)
	}
	running := steamRunning(w.SteamAppID)
	var pids []int
	if w.InstallDir != "" {
		pids = processesUnder(w.InstallDir)
	}
	return running || len(pids) > 0, pids, nil
}

func (platformFinder) terminate(pids []int, force bool) {
	if len(pids) > 0 {
		taskkill(pids, force)
	}
}

func steamRunning(appid uint32) bool {
	k, err := registry.OpenKey(registry.CURRENT_USER,
		`Software\Valve\Steam\Apps\`+strconv.FormatUint(uint64(appid), 10), registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue("Running")
	return err == nil && v == 1
}

// processesUnder lists processes whose image path is inside dir.
func processesUnder(dir string) []int {
	prefix := strings.ToLower(filepath.Clean(dir)) + `\`
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	var pids []int
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err := windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if p := imagePath(e.ProcessID); p != "" && strings.HasPrefix(strings.ToLower(p), prefix) {
			pids = append(pids, int(e.ProcessID))
		}
	}
	return pids
}

func imagePath(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}
