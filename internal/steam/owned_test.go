package steam

import (
	"context"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/steam/steamtest"
	"github.com/NicolasGuilloux/sunlight/internal/vdf"
)

// buildAppInfo encodes an appinfo.vdf of the given version.
func buildAppInfo(t *testing.T, version uint32, apps []AppInfo) []byte {
	t.Helper()
	var table []string
	enc := vdf.BinaryEncoder{}
	if version == appInfoV29 {
		enc.Table = &table
	}
	headerSize := 60
	if version == appInfoV27 {
		headerSize = 40
	}
	buf := binary.LittleEndian.AppendUint32(nil, version)
	buf = binary.LittleEndian.AppendUint32(buf, 1) // universe
	if version == appInfoV29 {
		buf = binary.LittleEndian.AppendUint64(buf, 0) // patched below
	}
	for _, a := range apps {
		root := vdf.NewObject("")
		ai := root.Add(vdf.NewObject("appinfo"))
		ai.Add(vdf.NewValue("appid", "1"))
		c := ai.Add(vdf.NewObject("common"))
		c.Add(vdf.NewValue("name", a.Name))
		c.Add(vdf.NewValue("type", a.Type))
		if len(a.Depots) > 0 {
			ds := ai.Add(vdf.NewObject("depots"))
			for _, d := range a.Depots {
				dn := ds.Add(vdf.NewObject(strconv.FormatUint(uint64(d.ID), 10)))
				dn.Add(vdf.NewValue("maxsize", strconv.FormatInt(d.Size, 10)))
			}
		}
		kv := enc.Encode(nil, root)
		buf = binary.LittleEndian.AppendUint32(buf, a.AppID)
		buf = binary.LittleEndian.AppendUint32(buf, uint32(headerSize+len(kv)))
		buf = append(buf, make([]byte, headerSize)...)
		buf = append(buf, kv...)
	}
	buf = binary.LittleEndian.AppendUint32(buf, 0)
	if version == appInfoV29 {
		binary.LittleEndian.PutUint64(buf[8:], uint64(len(buf)))
		buf = binary.LittleEndian.AppendUint32(buf, uint32(len(table)))
		for _, s := range table {
			buf = append(append(buf, s...), 0)
		}
	}
	return buf
}

// buildAppInfoShard encodes one appinfo_XX.vdf of the sharded cache (v2A).
// The second record is 2 bytes longer than the others, as in real files.
func buildAppInfoShard(t *testing.T, apps []AppInfo) []byte {
	t.Helper()
	var table []string
	enc := vdf.BinaryEncoder{Table: &table}
	var recs, blobs []byte
	for i, a := range apps {
		root := vdf.NewObject("")
		ai := root.Add(vdf.NewObject("appinfo"))
		ai.Add(vdf.NewValue("appid", strconv.FormatUint(uint64(a.AppID), 10)))
		c := ai.Add(vdf.NewObject("common"))
		c.Add(vdf.NewValue("name", a.Name))
		c.Add(vdf.NewValue("type", a.Type))
		blob := append(make([]byte, 20), enc.Encode(nil, root)...) // SHA-1, KeyValues
		rec := binary.LittleEndian.AppendUint32(nil, a.AppID)
		rec = binary.LittleEndian.AppendUint32(rec, uint32(len(blobs)))
		rec = binary.LittleEndian.AppendUint32(rec, uint32(len(blob)))
		size := 80
		if i == 1 {
			size = 82
		}
		recs = append(recs, append(rec, make([]byte, size-len(rec))...)...)
		blobs = append(blobs, blob...)
	}
	var strs []byte
	for _, s := range table {
		strs = append(append(strs, s...), 0)
	}
	buf := binary.LittleEndian.AppendUint32(nil, appInfoV2A)
	for _, v := range []int{1, 3, 256, len(apps), len(recs), len(table), len(strs), len(blobs)} {
		buf = binary.LittleEndian.AppendUint32(buf, uint32(v))
	}
	buf = append(buf, make([]byte, 8)...)
	return append(append(append(buf, recs...), strs...), blobs...)
}

func TestReadAppInfoShards(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "appcache")
	os.MkdirAll(filepath.Join(dir, "appinfo"), 0o755)
	os.WriteFile(filepath.Join(dir, "appinfo", "appinfo_03.vdf"), buildAppInfoShard(t, sampleApps[:3]), 0o644)
	os.WriteFile(filepath.Join(dir, "appinfo", "appinfo_4a.vdf"), buildAppInfoShard(t, sampleApps[3:]), 0o644)
	// A stale appinfo.vdf from an older client is ignored when shards exist.
	os.WriteFile(filepath.Join(dir, "appinfo.vdf"), buildAppInfo(t, appInfoV29, []AppInfo{{AppID: 570, Name: "Old", Type: "Game"}}), 0o644)
	all, err := ReadAppInfo(filepath.Join(dir, "appinfo.vdf"), nil)
	if err != nil || len(all) != 4 || all[570].Name != "Dota 2" || all[228980].Type != "Config" || !all[620].IsGame() {
		t.Fatalf("shards = %+v %v", all, err)
	}
	some, err := ReadAppInfo(filepath.Join(dir, "appinfo.vdf"), map[uint32]bool{620: true})
	if err != nil || len(some) != 1 || some[620].Name != "Portal 2" {
		t.Fatalf("filtered = %+v %v", some, err)
	}
	// A damaged shard: the other one is still read, with an error.
	os.WriteFile(filepath.Join(dir, "appinfo", "appinfo_03.vdf"), []byte("*DV\x07short"), 0o644)
	all, err = ReadAppInfo(filepath.Join(dir, "appinfo.vdf"), nil)
	if err == nil || len(all) != 1 || all[228980].Name == "" {
		t.Fatalf("damaged shard = %+v %v", all, err)
	}
	if _, err := ParseAppInfo(buildAppInfoShard(t, sampleApps)[:200], nil); err == nil {
		t.Error("truncated shard accepted")
	}
}

var sampleApps = []AppInfo{
	{AppID: 570, Name: "Dota 2", Type: "Game"},
	{AppID: 620, Name: "Portal 2", Type: "Game"},
	{AppID: 1493710, Name: "Proton Experimental", Type: "Tool"},
	{AppID: 228980, Name: "Steamworks Common Redistributables", Type: "Config"},
}

func TestParseAppInfoVersions(t *testing.T) {
	for _, v := range []uint32{appInfoV27, appInfoV28, appInfoV29} {
		data := buildAppInfo(t, v, sampleApps)
		all, err := ParseAppInfo(data, nil)
		if err != nil {
			t.Fatalf("v%x: %v", v, err)
		}
		if len(all) != 4 || all[620].Name != "Portal 2" || all[1493710].IsGame() || !all[570].IsGame() {
			t.Errorf("v%x: %+v", v, all)
		}
		some, err := ParseAppInfo(data, map[uint32]bool{570: true})
		if err != nil || len(some) != 1 {
			t.Errorf("v%x filtered: %+v %v", v, some, err)
		}
	}
	if _, err := ParseAppInfo([]byte{1, 2, 3, 4, 5, 6, 7, 8}, nil); err == nil {
		t.Error("unknown magic accepted")
	}
	data := buildAppInfo(t, appInfoV28, sampleApps)
	if _, err := ParseAppInfo(data[:len(data)-10], nil); err == nil {
		t.Error("truncated file accepted")
	}
}

func TestLoginUsers(t *testing.T) {
	root := t.TempDir()
	copyFile(t, "testdata/loginusers.vdf", filepath.Join(root, "config", "loginusers.vdf"))
	u, err := CurrentUser(root, "")
	if err != nil {
		t.Fatal(err)
	}
	if u.SteamID64 != "76561197960287930" || u.AccountID() != "22202" || u.PersonaName != "Gabe" {
		t.Errorf("user = %+v (account %s)", u, u.AccountID())
	}
	u, _ = CurrentUser(root, "76561198000000001")
	if u.AccountName != "other" {
		t.Errorf("explicit steamid not honoured: %+v", u)
	}
}

func TestLocalOwned(t *testing.T) {
	in := steamtest.New(t, []string{"570", "228980", "1493710"}, []string{"1145360"})
	copyFile(t, "testdata/loginusers.vdf", filepath.Join(in.Root, "config", "loginusers.vdf"))
	copyFile(t, "testdata/localconfig.vdf", filepath.Join(in.Root, "userdata", "22202", "config", "localconfig.vdf"))
	if err := os.MkdirAll(filepath.Join(in.Root, "appcache"), 0o755); err != nil {
		t.Fatal(err)
	}
	apps := append(append([]AppInfo(nil), sampleApps...), AppInfo{AppID: 1145360, Name: "Hades", Type: "game"})
	apps[1].Depots = []Depot{{ID: 621, Size: 13e9}} // Portal 2
	if err := os.WriteFile(filepath.Join(in.Root, "appcache", "appinfo.vdf"), buildAppInfo(t, appInfoV29, apps), 0o644); err != nil {
		t.Fatal(err)
	}
	src := &LocalOwned{Root: in.Root, Installed: func() []AppManifest {
		var out []AppManifest
		for _, lib := range []string{in.Root, in.Extra} {
			paths, _ := ManifestPaths(lib)
			for _, p := range paths {
				m, err := ReadAppManifest(p)
				if err != nil {
					t.Fatal(err)
				}
				out = append(out, m)
			}
		}
		return out
	}}
	games, err := src.OwnedGames(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, g := range games {
		names = append(names, g.Name)
	}
	// 570 + 620 from localconfig, 1145360 installed; tools and unknown 999999 dropped.
	if got := strings.Join(names, ","); got != "Dota 2,Portal 2,Hades" {
		t.Errorf("games = %s", got)
	}
	if games[0].PlaytimeMinutes != 5321 {
		t.Errorf("playtime = %d", games[0].PlaytimeMinutes)
	}
	// Portal 2 is not installed: its size comes from the app cache.
	if games[1].InstallSize != 13e9 || games[0].InstallSize != 0 {
		t.Errorf("install sizes %d %d", games[0].InstallSize, games[1].InstallSize)
	}
}

func TestLocalOwnedWithoutAppInfo(t *testing.T) {
	in := steamtest.New(t, []string{"570"}, nil)
	src := &LocalOwned{Root: in.Root, Installed: func() []AppManifest {
		m, _ := ReadAppManifest(filepath.Join(in.Root, "steamapps", "appmanifest_570.acf"))
		return []AppManifest{m}
	}}
	games, err := src.OwnedGames(context.Background())
	if err != nil || len(games) != 1 || games[0].Name != "Dota 2" {
		t.Errorf("games = %+v err = %v", games, err)
	}
}

func TestWebAPI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/IPlayerService/GetOwnedGames/v1/" {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		if q.Get("key") != "KEY" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if q.Get("steamid") != "76561197960287930" || q.Get("include_appinfo") != "1" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Write([]byte(`{"response":{"game_count":2,"games":[
			{"appid":570,"name":"Dota 2","playtime_forever":5321,"img_icon_url":"x","rtime_last_played":1732600000},
			{"appid":620,"name":"Portal 2","playtime_forever":610,"rtime_last_played":0}]}}`))
	}))
	defer srv.Close()

	api := &WebAPI{Key: "KEY", SteamID: "76561197960287930", BaseURL: srv.URL}
	games, err := api.OwnedGames(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(games) != 2 || games[1].Name != "Portal 2" || games[0].LastPlayed != 1732600000 {
		t.Errorf("games = %+v", games)
	}

	api.Key = "WRONG"
	if _, err := api.OwnedGames(context.Background()); err == nil || strings.Contains(err.Error(), "WRONG") {
		t.Errorf("expected an error without the key in it, got %v", err)
	}
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		t.Fatal(err)
	}
}
