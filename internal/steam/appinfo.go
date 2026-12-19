package steam

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/NicolasGuilloux/sunlight/internal/vdf"
)

// appinfo.vdf magic numbers (little-endian uint32 at offset 0).
const (
	appInfoV27 = 0x07564427
	appInfoV28 = 0x07564428 // adds a SHA-1 of the binary data per entry
	appInfoV29 = 0x07564429 // keys moved to a string table (Dec 2024)
	// appInfoV2A is the sharded cache, appcache/appinfo/appinfo_XX.vdf
	// (seen Dec 2026, replaces appcache/appinfo.vdf).
	appInfoV2A = 0x0756442a
)

// AppInfo is the subset of appcache/appinfo.vdf data we use.
type AppInfo struct {
	AppID uint32
	Name  string
	Type  string // "game", "tool", "application", "dlc", "config", "demo", ...
	// InstallDir is the folder name under steamapps/common (config.installdir).
	InstallDir string
	// Depots are the app's own content depots (not DLC, not shared
	// redistributables from other apps), with their public size.
	Depots []Depot
}

// Depot is one content depot of an app (appinfo depots section).
type Depot struct {
	ID       uint32
	OSList   []string // "windows", "linux", "macos"; empty: every OS
	Language string   // "" for every language
	Size     int64    // installed size of the public branch (bytes)
}

// InstallSize estimates the disk space the app needs on goos ("linux",
// "windows", "darwin"): the depots for that OS (Windows ones on Linux when
// there is no Linux depot, as Proton does) without language-specific ones.
// 0 when unknown.
func (a AppInfo) InstallSize(goos string) int64 {
	want := map[string]string{"linux": "linux", "windows": "windows", "darwin": "macos"}[goos]
	has := func(os string) bool {
		for _, d := range a.Depots {
			for _, o := range d.OSList {
				if o == os {
					return true
				}
			}
		}
		return false
	}
	if want == "linux" && !has("linux") {
		want = "windows"
	}
	var total int64
	for _, d := range a.Depots {
		if d.Language != "" {
			continue
		}
		ok := len(d.OSList) == 0
		for _, o := range d.OSList {
			if o == want {
				ok = true
			}
		}
		if ok {
			total += d.Size
		}
	}
	return total
}

// IsGame reports whether the app is something a user would launch.
func (a AppInfo) IsGame() bool {
	switch strings.ToLower(a.Type) {
	case "game", "demo", "application", "beta":
		return true
	}
	return false
}

// ReadAppInfo reads the client's app cache, decoding only the apps in want
// (all apps when want is nil). path is appcache/appinfo.vdf; the shards of
// the current clients, appcache/appinfo/appinfo_*.vdf next to it, are read
// instead when they exist. The cache is maintained by the Steam client with
// every app it has seen, owned or not. A damaged shard does not hide the
// others: their apps are returned with the first error.
func ReadAppInfo(path string, want map[uint32]bool) (map[uint32]AppInfo, error) {
	shards, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "appinfo", "appinfo_*.vdf"))
	if len(shards) == 0 {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		return ParseAppInfo(data, want)
	}
	out := map[uint32]AppInfo{}
	var first error
	for _, f := range shards {
		data, err := os.ReadFile(f)
		var infos map[uint32]AppInfo
		if err == nil {
			infos, err = ParseAppInfo(data, want)
		}
		for id, a := range infos {
			out[id] = a
		}
		if err != nil && first == nil {
			first = fmt.Errorf("%s: %w", filepath.Base(f), err)
		}
	}
	return out, first
}

// ParseAppInfo parses the contents of appinfo.vdf (v27 to v29) or of one
// shard of the sharded cache (v2A).
func ParseAppInfo(data []byte, want map[uint32]bool) (map[uint32]AppInfo, error) {
	if len(data) >= 4 && binary.LittleEndian.Uint32(data) == appInfoV2A {
		return parseAppInfoShard(data, want)
	}
	if len(data) < 8 {
		return nil, fmt.Errorf("appinfo: file too short")
	}
	magic := binary.LittleEndian.Uint32(data)
	pos := 8
	headerSize := 60 // infoState, lastUpdated, picsToken, sha1, changeNumber, binary sha1
	var dec vdf.BinaryDecoder
	end := len(data)
	switch magic {
	case appInfoV27:
		headerSize = 40
	case appInfoV28:
	case appInfoV29:
		if len(data) < 16 {
			return nil, fmt.Errorf("appinfo: file too short")
		}
		off := int64(binary.LittleEndian.Uint64(data[8:]))
		pos = 16
		if off < 16 || off >= int64(len(data)) {
			return nil, fmt.Errorf("appinfo: bad string table offset %d", off)
		}
		table, err := parseStringTable(data[off:])
		if err != nil {
			return nil, err
		}
		dec.StringTable = table
		end = int(off)
	default:
		return nil, fmt.Errorf("appinfo: unsupported version 0x%08x", magic)
	}

	out := map[uint32]AppInfo{}
	for {
		if end-pos < 4 {
			return out, fmt.Errorf("appinfo: truncated at offset %d", pos)
		}
		appid := binary.LittleEndian.Uint32(data[pos:])
		pos += 4
		if appid == 0 {
			return out, nil
		}
		if end-pos < 4 {
			return out, fmt.Errorf("appinfo: truncated at offset %d", pos)
		}
		size := int(binary.LittleEndian.Uint32(data[pos:]))
		pos += 4
		if size < headerSize || end-pos < size {
			return out, fmt.Errorf("appinfo: bad entry size %d for app %d", size, appid)
		}
		entry := data[pos : pos+size]
		pos += size
		if want != nil && !want[appid] {
			continue
		}
		kv, _, err := dec.Decode(entry[headerSize:])
		if err != nil {
			return out, fmt.Errorf("appinfo: app %d: %w", appid, err)
		}
		out[appid] = appInfoFrom(appid, kv)
	}
}

func appInfoFrom(appid uint32, kv *vdf.Node) AppInfo {
	common := kv.Get("appinfo", "common")
	return AppInfo{AppID: appid, Name: common.String("name"), Type: common.String("type"),
		InstallDir: kv.String("appinfo", "config", "installdir"), Depots: parseDepots(kv.Get("appinfo", "depots"))}
}

// parseAppInfoShard parses one appinfo_XX.vdf of the sharded cache. Layout,
// reverse-engineered from real files (little-endian):
//
//	header (44 bytes): magic, universe, shard index, shard count, app count,
//	  size of the records, string count, size of the strings, size of the
//	  data, then 8 bytes (a hash);
//	records: per app its id, data offset and size, then PICS fields
//	  (change number, last update, token, SHA-1...). Usually 80 bytes, but
//	  some are longer, so they are not walked;
//	strings: the key table of the binary KeyValues, NUL-terminated;
//	data: per app a 20-byte SHA-1 and binary KeyValues ("appinfo", with
//	  "appid"), back to back.
//
// The data section is self-delimiting, so it is read on its own.
func parseAppInfoShard(data []byte, want map[uint32]bool) (map[uint32]AppInfo, error) {
	const headerSize = 44
	if len(data) < headerSize {
		return nil, fmt.Errorf("appinfo: file too short")
	}
	u32 := func(i int) int { return int(binary.LittleEndian.Uint32(data[4*i:])) }
	count, recSize, nStrings, strSize, dataSize := u32(4), u32(5), u32(6), u32(7), u32(8)
	if recSize < 0 || strSize < 0 || dataSize < 0 || headerSize+recSize+strSize+dataSize != len(data) {
		return nil, fmt.Errorf("appinfo: shard sizes do not match the file (%d bytes)", len(data))
	}
	strStart := headerSize + recSize
	table, err := splitStrings(data[strStart:strStart+strSize], nStrings)
	if err != nil {
		return nil, err
	}
	dec := vdf.BinaryDecoder{StringTable: table}
	out := map[uint32]AppInfo{}
	pos, end := strStart+strSize, len(data)
	for n := 0; pos < end; n++ {
		if n >= count || end-pos < 20 {
			return out, fmt.Errorf("appinfo: shard data truncated at offset %d", pos)
		}
		kv, used, err := dec.Decode(data[pos+20 : end])
		if err != nil {
			return out, fmt.Errorf("appinfo: shard entry %d: %w", n, err)
		}
		pos += 20 + used
		id, err := strconv.ParseUint(kv.String("appinfo", "appid"), 10, 32)
		if err != nil {
			continue
		}
		if appid := uint32(id); want == nil || want[appid] {
			out[appid] = appInfoFrom(appid, kv)
		}
	}
	return out, nil
}

// splitStrings reads n NUL-terminated strings.
func splitStrings(data []byte, n int) ([]string, error) {
	if n < 0 || n > len(data) {
		return nil, fmt.Errorf("appinfo: string count %d too large", n)
	}
	table := make([]string, 0, n)
	for i := 0; i < n; i++ {
		j := bytes.IndexByte(data, 0)
		if j < 0 {
			return nil, fmt.Errorf("appinfo: truncated string table")
		}
		table = append(table, string(data[:j]))
		data = data[j+1:]
	}
	return table, nil
}

func parseStringTable(data []byte) ([]string, error) {
	if len(data) < 4 {
		return nil, fmt.Errorf("appinfo: truncated string table")
	}
	return splitStrings(data[4:], int(binary.LittleEndian.Uint32(data)))
}

// parseDepots reads the depots section: numbered depots with
// config.oslist, config.language, manifests.public.size (maxsize in older
// entries); DLC depots (dlcappid), shared redistributables (depotfromapp,
// sharedinstall) and low-violence variants are skipped.
func parseDepots(n *vdf.Node) []Depot {
	if n == nil {
		return nil
	}
	var out []Depot
	for _, d := range n.Children {
		id, err := strconv.ParseUint(d.Key, 10, 32)
		if err != nil || !d.IsObject() {
			continue // branches, baselanguages, ...
		}
		if d.String("dlcappid") != "" || d.String("depotfromapp") != "" || d.String("sharedinstall") == "1" ||
			d.String("config", "lowviolence") == "1" {
			continue
		}
		size := d.Int64("manifests", "public", "size")
		if size == 0 {
			size = d.Int64("maxsize")
		}
		var oslist []string
		for _, o := range strings.Split(d.String("config", "oslist"), ",") {
			if o = strings.TrimSpace(strings.ToLower(o)); o != "" {
				oslist = append(oslist, o)
			}
		}
		out = append(out, Depot{ID: uint32(id), OSList: oslist, Language: d.String("config", "language"), Size: size})
	}
	return out
}
