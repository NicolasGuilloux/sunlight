package steam

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"strings"

	"github.com/NicolasGuilloux/sunlight/internal/vdf"
)

// appinfo.vdf magic numbers (little-endian uint32 at offset 0).
const (
	appInfoV27 = 0x07564427
	appInfoV28 = 0x07564428 // adds a SHA-1 of the binary data per entry
	appInfoV29 = 0x07564429 // keys moved to a string table (Dec 2024)
)

// AppInfo is the subset of appcache/appinfo.vdf data we use.
type AppInfo struct {
	AppID uint32
	Name  string
	Type  string // "game", "tool", "application", "dlc", "config", "demo", ...
}

// IsGame reports whether the app is something a user would launch.
func (a AppInfo) IsGame() bool {
	switch strings.ToLower(a.Type) {
	case "game", "demo", "application", "beta":
		return true
	}
	return false
}

// ReadAppInfo reads appinfo.vdf, decoding only the apps in want (all apps
// when want is nil). The file is a binary cache maintained by the Steam client
// with every app it has seen, owned or not.
func ReadAppInfo(path string, want map[uint32]bool) (map[uint32]AppInfo, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseAppInfo(data, want)
}

// ParseAppInfo parses the contents of appinfo.vdf (v27 to v29).
func ParseAppInfo(data []byte, want map[uint32]bool) (map[uint32]AppInfo, error) {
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
		common := kv.Get("appinfo", "common")
		out[appid] = AppInfo{AppID: appid, Name: common.String("name"), Type: common.String("type")}
	}
}

func parseStringTable(data []byte) ([]string, error) {
	if len(data) < 4 {
		return nil, fmt.Errorf("appinfo: truncated string table")
	}
	n := int(binary.LittleEndian.Uint32(data))
	data = data[4:]
	if n > len(data) {
		return nil, fmt.Errorf("appinfo: string table count %d too large", n)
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
