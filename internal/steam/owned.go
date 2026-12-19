package steam

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/vdf"
)

// steamID64Base converts between SteamID64 and the 32-bit account id used
// for userdata/<accountid>.
const steamID64Base = 76561197960265728

// OwnedGame is a game the account owns (or, for the local fallback, a game
// the account has used on this machine).
type OwnedGame struct {
	AppID           uint32
	Name            string
	PlaytimeMinutes int64
	LastPlayed      int64 // unix seconds, 0 if unknown
	// InstallSize estimates the disk space an install needs (local source:
	// appinfo depots for this OS), 0 when unknown.
	InstallSize int64
}

// OwnedSource provides the owned games list.
type OwnedSource interface {
	Kind() string // "web_api" or "local"
	OwnedGames(ctx context.Context) ([]OwnedGame, error)
}

// ---------------------------------------------------------------------------
// Steam Web API

// WebAPI queries IPlayerService/GetOwnedGames. It needs a Web API key
// (https://steamcommunity.com/dev/apikey) and the account SteamID64; the
// profile's game details must be visible to the key owner (always true for
// one's own key).
type WebAPI struct {
	Key     string
	SteamID string
	BaseURL string // default https://api.steampowered.com
	Client  *http.Client
}

func (w *WebAPI) Kind() string { return "web_api" }

type ownedGamesResponse struct {
	Response struct {
		GameCount int `json:"game_count"`
		Games     []struct {
			AppID           uint32 `json:"appid"`
			Name            string `json:"name"`
			PlaytimeForever int64  `json:"playtime_forever"`
			RTimeLastPlayed int64  `json:"rtime_last_played"`
		} `json:"games"`
	} `json:"response"`
}

// OwnedGames calls the Web API.
func (w *WebAPI) OwnedGames(ctx context.Context) ([]OwnedGame, error) {
	base := w.BaseURL
	if base == "" {
		base = "https://api.steampowered.com"
	}
	q := url.Values{
		"key":                       {w.Key},
		"steamid":                   {w.SteamID},
		"include_appinfo":           {"1"},
		"include_played_free_games": {"1"},
		"format":                    {"json"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/IPlayerService/GetOwnedGames/v1/?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	client := w.Client
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		// Do not leak the key: url.Error includes the full URL.
		var uerr *url.Error
		if errors.As(err, &uerr) {
			return nil, fmt.Errorf("steam web api: %w", uerr.Err)
		}
		return nil, fmt.Errorf("steam web api: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return nil, fmt.Errorf("steam web api: HTTP %d (check the API key and SteamID64)", resp.StatusCode)
	}
	var body ownedGamesResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&body); err != nil {
		return nil, fmt.Errorf("steam web api: decode: %w", err)
	}
	out := make([]OwnedGame, 0, len(body.Response.Games))
	for _, g := range body.Response.Games {
		out = append(out, OwnedGame{AppID: g.AppID, Name: g.Name, PlaytimeMinutes: g.PlaytimeForever, LastPlayed: g.RTimeLastPlayed})
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Local fallback

// LoginUser is an entry of config/loginusers.vdf.
type LoginUser struct {
	SteamID64   string
	AccountName string
	PersonaName string
	MostRecent  bool
	Timestamp   int64
}

// AccountID returns the 32-bit account id (userdata folder name).
func (u LoginUser) AccountID() string {
	id, err := strconv.ParseUint(u.SteamID64, 10, 64)
	if err != nil || id < steamID64Base {
		return ""
	}
	return strconv.FormatUint(id-steamID64Base, 10)
}

// ReadLoginUsers parses <root>/config/loginusers.vdf, most recent first.
func ReadLoginUsers(root string) ([]LoginUser, error) {
	data, err := os.ReadFile(filepath.Join(root, "config", "loginusers.vdf"))
	if err != nil {
		return nil, err
	}
	doc, err := vdf.ParseBytes(data)
	if err != nil {
		return nil, err
	}
	var users []LoginUser
	for _, c := range doc.Child("users").Children {
		if !c.IsObject() {
			continue
		}
		users = append(users, LoginUser{
			SteamID64:   c.Key,
			AccountName: c.String("AccountName"),
			PersonaName: c.String("PersonaName"),
			MostRecent:  c.String("MostRecent") == "1" || c.String("mostrecent") == "1",
			Timestamp:   c.Int64("Timestamp"),
		})
	}
	sort.SliceStable(users, func(i, j int) bool {
		if users[i].MostRecent != users[j].MostRecent {
			return users[i].MostRecent
		}
		return users[i].Timestamp > users[j].Timestamp
	})
	return users, nil
}

// CurrentUser picks the configured SteamID64 if it logged in on this machine,
// else the most recent login.
func CurrentUser(root, steamID64 string) (LoginUser, error) {
	users, err := ReadLoginUsers(root)
	if err != nil {
		return LoginUser{}, err
	}
	for _, u := range users {
		if steamID64 == "" || u.SteamID64 == steamID64 {
			return u, nil
		}
	}
	if steamID64 != "" {
		return LoginUser{SteamID64: steamID64}, nil
	}
	return LoginUser{}, errors.New("no Steam user in loginusers.vdf")
}

// LocalOwned approximates the owned games without a Web API key: every app
// recorded in userdata/<accountid>/config/localconfig.vdf (apps launched or
// installed with this account) plus the installed manifests, named and
// filtered with the client's app cache (appcache/appinfo). Games owned but never touched on this
// PC are missing; the Web API is the only complete source.
type LocalOwned struct {
	Root      string
	SteamID64 string // optional, defaults to the most recent login
	// Installed returns the installed appids (from the manifests).
	Installed func() []AppManifest
}

func (l *LocalOwned) Kind() string { return "local" }

// OwnedGames reads the local files.
func (l *LocalOwned) OwnedGames(ctx context.Context) ([]OwnedGame, error) {
	games := map[uint32]*OwnedGame{}
	var warn error

	user, err := CurrentUser(l.Root, l.SteamID64)
	if err == nil && user.AccountID() != "" {
		apps, err := readLocalConfigApps(filepath.Join(l.Root, "userdata", user.AccountID(), "config", "localconfig.vdf"))
		if err != nil {
			warn = err
		}
		for _, g := range apps {
			g := g
			games[g.AppID] = &g
		}
	} else if err != nil {
		warn = err
	}

	if l.Installed != nil {
		for _, m := range l.Installed() {
			g, ok := games[m.AppID]
			if !ok {
				g = &OwnedGame{AppID: m.AppID}
				games[m.AppID] = g
			}
			if g.Name == "" {
				g.Name = m.Name
			}
			if g.LastPlayed == 0 {
				g.LastPlayed = m.LastPlayed
			}
		}
	}

	ids := make(map[uint32]bool, len(games))
	for id := range games {
		ids[id] = true
	}
	infos, err := ReadAppInfo(filepath.Join(l.Root, "appcache", "appinfo.vdf"), ids)
	if err != nil && infos == nil {
		infos = map[uint32]AppInfo{}
		if warn == nil {
			warn = err
		}
	}

	out := make([]OwnedGame, 0, len(games))
	for id, g := range games {
		if info, ok := infos[id]; ok {
			if !info.IsGame() {
				continue
			}
			if info.Name != "" {
				g.Name = info.Name
			}
			g.InstallSize = info.InstallSize(runtime.GOOS)
		} else if g.Name == "" {
			// Unknown to the app cache and not installed: most likely a
			// tool, a DLC or a removed app. Skip rather than show "App 123".
			continue
		}
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AppID < out[j].AppID })
	if len(out) == 0 && warn != nil {
		return nil, warn
	}
	return out, nil
}

// readLocalConfigApps reads UserLocalConfigStore/Software/Valve/Steam/apps.
func readLocalConfigApps(path string) ([]OwnedGame, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	doc, err := vdf.ParseBytes(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	apps := doc.Get("UserLocalConfigStore", "Software", "Valve", "Steam", "apps")
	var out []OwnedGame
	for _, a := range apps.Children {
		id, err := strconv.ParseUint(a.Key, 10, 32)
		if err != nil || !a.IsObject() {
			continue
		}
		out = append(out, OwnedGame{
			AppID:           uint32(id),
			PlaytimeMinutes: a.Int64("Playtime"),
			LastPlayed:      a.Int64("LastPlayed"),
		})
	}
	return out, nil
}
