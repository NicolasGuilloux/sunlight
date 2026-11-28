# Sunlight

Companion service for [Moonshine](https://github.com/NicolasGuilloux/moonshine-iOS). It runs next to Sunshine on the gaming PC (Linux or Windows), aggregates game stores (Steam first) and lets Moonshine list, install and track games without starting a stream.

See [COMPANION.md](COMPANION.md) for the design notes and the decisions taken for the open questions.

**Status:** step 1 of the plan (Steam MVP, server side). Unit-tested and tried against a fake Steam installation and in Docker; **not yet tried against a real Steam client**. See [What still needs a real PC](#what-still-needs-a-real-pc).

## Features

- Installed Steam games from `libraryfolders.vdf` and `appmanifest_*.acf` (all library folders).
- Owned games from the Steam Web API (`GetOwnedGames`) when a key is configured, otherwise from local files (`localconfig.vdf` of the last login, installed manifests, names and types from the binary `appcache/appinfo.vdf`).
- Install / uninstall through `steam://install/<appid>` and `steam://uninstall/<appid>`.
- Download progress from the appmanifest counters (bytes, percent, smoothed speed, ETA), pushed over Server-Sent Events.
- Pairing with a PIN, long-lived bearer tokens, HTTPS with a self-signed certificate, LAN-only by default.
- mDNS advertisement as `_moonshine._tcp`.
- Single static binary for linux/amd64, linux/arm64 and windows/amd64; small Docker image for a steam-headless sidecar.

## Build

Requires Go 1.26 or newer.

```sh
make build      # bin/sunlight for this machine
make cross      # bin/sunlight-linux-amd64, -linux-arm64, -windows-amd64.exe
make check      # go vet (host, linux, windows) + tests
make docker     # container image
```

## Running

### Linux: steam-headless sidecar (recommended)

[`deploy/docker-compose.yml`](deploy/docker-compose.yml) runs Sunlight next to [steam-headless](https://github.com/Steam-Headless/docker-steam-headless):

- Sunlight mounts the steam-headless home and game libraries **read-only, at the same paths** as in steam-headless (`libraryfolders.vdf` stores absolute paths). If you cannot keep the paths, translate them with `SUNLIGHT_PATH_MAP=/mnt/games=/games`.
- Both containers share a `sunlight-run` volume mounted at `/run/sunlight`. At startup the sidecar copies its own binary there (`SUNLIGHT_EXPORT_BINARY`).
- [`deploy/steam-headless/sunlight-agent.sh`](deploy/steam-headless/sunlight-agent.sh), installed as a steam-headless init script, starts `sunlight agent` inside steam-headless. The agent listens on `/run/sunlight/agent.sock` and runs `steam steam://install/<appid>` next to the client when the sidecar asks. It accepts nothing but `steam://install|uninstall/<digits>` and never runs commands received over the socket.
- Host networking: the LAN filter sees the real client addresses and mDNS reaches the network.
- Run the sidecar with the uid/gid of the steam-headless user (`PUID`/`PGID`, 1000 by default).

```sh
cd deploy
docker compose up -d
docker compose logs -f sunlight                       # certificate fingerprint, pairing requests
docker compose exec sunlight sunlight pair approve 1234
```

With `SUNLIGHT_LAUNCHER=auto` (default) the sidecar uses the agent socket when it exists, then a `steam` command in `PATH`, then `~/.steam/steam.pipe` (experimental, see below).

### Linux: inside the steam-headless container, or on a desktop

Copy the binary and start it as the Steam user, for example from a steam-headless init script:

```sh
sunlight --launcher exec        # runs `steam steam://...`, the client forwards it to the running instance
```

### Windows

Run `sunlight-windows-amd64.exe` as the user logged in to Steam. The Steam root comes from `HKCU\Software\Valve\Steam\SteamPath`, and commands go through `steam.exe` (`HKCU\...\SteamExe`). To start it at logon, create a scheduled task "At log on" for that user. The binary also supports running as a Windows service, but a service runs in session 0 under another account where the user's registry hive and Steam client are out of reach, so the scheduled task is the recommended setup for now.

## Configuration

Every flag has an environment variable: `--steam-api-key` is `SUNLIGHT_STEAM_API_KEY`, and so on. `sunlight serve -h` lists them all.

| Flag | Default | Purpose |
| --- | --- | --- |
| `--listen` | `:47900` | HTTPS address (clear of Sunshine's 47984-48010). |
| `--data-dir` | user config dir + `/sunlight` (`/data` in Docker) | Certificate, `state.json` (server id, paired clients, hashed tokens), `admin.json`. |
| `--name` | host name | Name shown in Moonshine and mDNS. |
| `--steam-root` | auto | Steam root (the folder containing `steamapps`). |
| `--steam-api-key` / `--steam-api-key-file` | | Steam Web API key ([get one](https://steamcommunity.com/dev/apikey)). Enables the complete owned list. |
| `--steam-id` | last login | SteamID64 used with the Web API and to pick the local user. |
| `--path-map` | | `FROM=TO[,FROM=TO]` prefixes to translate library paths. |
| `--launcher` | `auto` | `auto`, `exec`, `pipe` or `agent`. |
| `--steam-cmd` | `steam` / `steam.exe` | Client command for `exec`. |
| `--agent-socket` | `/run/sunlight/agent.sock` in Docker | Agent socket for `agent` / `auto`. |
| `--confirm-cmd`, `--confirm-delay` | none, 3s | Shell command run after an install/uninstall URI, to accept the client dialog (see below). Gets `SUNLIGHT_STEAM_URI`, `SUNLIGHT_ACTION`, `SUNLIGHT_APPID`. With the agent, set it on the agent side. |
| `--allow-cidr` | | Extra networks allowed besides the LAN, for example `100.64.0.0/10` for Tailscale. |
| `--allow-any` | `false` | Disable the network filter. |
| `--mdns` | `true` | Advertise `_moonshine._tcp`. |
| `--sunshine-state` | auto | `sunshine_state.json`, to publish Sunshine's unique id. |
| `--export-binary` | | Copy the executable to this path at startup. |

`sunlight agent` takes `--agent-socket`, `--steam-cmd`, `--confirm-cmd`, `--confirm-delay`.

## Pairing

1. Moonshine generates a 4-8 digit PIN, shows it and calls `POST /v1/pair` with `{"name": "...", "pin": "..."}`. It gets a `pair_id` and the certificate fingerprint.
2. Sunlight logs the request. On the PC (or `docker compose exec sunlight ...`), the owner runs `sunlight pair approve <PIN>` (`sunlight pair list` shows pending requests).
3. Moonshine polls `GET /v1/pair/{pair_id}` and receives the token once: `{"status": "approved", "token": "...", "fingerprint": "..."}`. It pins the certificate fingerprint and keeps the token in the Keychain.
4. Every other call sends `Authorization: Bearer <token>`. `sunlight clients list` and `sunlight clients revoke <id>` manage devices.

Pending requests expire after 5 minutes and at most 5 can be pending. If two requests use the same PIN, approval asks for the request id. Only token hashes are stored. The admin commands use a separate HTTP listener bound to `127.0.0.1` on a random port, with a random admin token, both written to `<data-dir>/admin.json` (mode 0600). The LAN port never serves the admin API.

## API

Base URL `https://<pc>:47900`, JSON everywhere. Errors look like `{"error": {"code": "not_found", "message": "..."}}`.

| Method & path | Auth | Description |
| --- | --- | --- |
| `GET /v1/info` | none | Name, server id, version, API version, stores, certificate fingerprint, Sunshine id, `paired` (true if the sent token is valid). |
| `POST /v1/pair` | none | Start pairing (`202`). |
| `GET /v1/pair/{id}` | none | `pending`, or `approved` with the token (once). |
| `GET /v1/games` | token | `{"games": [...]}`. Query: `store=steam`, `installed=true\|false`, `refresh=true` (re-query owned games, rescan). |
| `GET /v1/games/{store}/{id}` | token | One game. |
| `POST /v1/games/{store}/{id}/install` | token | `202` with a download. `409 already_installed`, `503 store_unavailable` when the client cannot be reached. Idempotent while pending. |
| `POST /v1/games/{store}/{id}/uninstall` | token | `202`. `409 not_installed` / `busy`. |
| `GET /v1/downloads` | token | `{"downloads": [...]}`: requested, queued, downloading, paused, uninstalling. |
| `GET /v1/events` | token | Server-Sent Events, see below. |
| `GET /v1/system` | token | Version, platform, uptime, libraries with free/total bytes, Steam status (root, launcher, owned source and count, user). |

A game:

```json
{
  "store": "steam", "id": "1145360", "name": "Hades",
  "installed": false, "owned": true, "state": "downloading",
  "size_on_disk": 2147483648, "install_dir": "/mnt/games/SteamLibrary/steamapps/common/Hades",
  "library": "/mnt/games/SteamLibrary", "build_id": "16012345",
  "last_played": "2024-11-26T05:46:40Z", "playtime_minutes": 1234,
  "artwork": {
    "portrait": "https://cdn.cloudflare.steamstatic.com/steam/apps/1145360/library_600x900.jpg",
    "hero": ".../library_hero.jpg", "logo": ".../logo.png", "header": ".../header.jpg"
  },
  "progress": {"bytes_downloaded": 5617283945, "bytes_total": 11234567890, "percent": 50,
               "speed_bps": 31457280, "eta_seconds": 178}
}
```

States: `not_installed`, `install_requested` (URI sent, Steam has not written a manifest yet), `queued`, `downloading`, `paused`, `update_required`, `uninstalling`, `installed`.

Events (`event:` line; `data:` is `{"id", "type", "time", "data"}`):

| Type | Data |
| --- | --- |
| `snapshot` | First event of every connection: `{"downloads": [...]}`. |
| `install.requested` | Download. |
| `install.attention` | Download with a `hint`: no reaction from Steam 30 s after the request, the client probably shows a dialog. |
| `download.state` | `{store, id, name, from, to}`. |
| `download.progress` | Download (sent when the byte counters move). |
| `install.finished`, `uninstall.requested`, `uninstall.finished` | `{store, id, name}`. |
| `install.expired` | Request without a reaction after 15 minutes. |
| `library.changed` | none: refetch `/v1/games`. |

A `: ping` comment is sent every 15 s.

## How installs work, and the open questions

- **Reaching the client from a sidecar.** Sunlight never needs to share a process namespace with Steam. The chosen path is the agent: the same binary, started inside steam-headless, receives URIs over a Unix socket in a shared volume and runs `steam <uri>` there, which is the documented way to hand a URI to a running client. Tested between two Linux containers with a fake `steam`. The alternative `pipe` mode writes the URI to `~/.steam/steam.pipe`, the FIFO the Linux client reads commands from. It needs no agent, but the format of that pipe is undocumented, so it is experimental.
- **Install dialog.** `steam://install/<appid>` most likely opens Steam's install dialog (library folder and shortcuts) instead of starting right away. Sunlight handles both cases: the download shows as `install_requested`, and after 30 s without a manifest it publishes `install.attention` with a hint so Moonshine can tell the user to confirm on the PC. To make it hands-free, set a confirm command, for example with xdotool on the steam-headless display (`xdotool search --sync --onlyvisible --name "^Install" windowactivate --sync key Return`). The window title still needs checking on the real client. Uninstall works the same way.
- **Steam Web API key.** Optional. Without it, the owned list only contains games used or installed on this PC with this account.

## What still needs a real PC

- `steam steam://install/<appid>` through the agent on steam-headless: the init.d location, the user the script runs as, `DISPLAY`.
- Whether the install and uninstall dialogs appear, their window titles, and a working `--confirm-cmd`.
- `pipe` mode: does the client accept a bare `steam://...` line on `~/.steam/steam.pipe`?
- How often Steam rewrites the appmanifest during a download (it decides how smooth the progress is), and the `StateFlags` values seen during download, pause, update and uninstall.
- `appinfo.vdf` parsing on a current client (v29 format, tested on synthetic files only).
- mDNS visibility from an iPhone with host networking (could not be checked from the dev machine).
- Windows: registry detection, `steam.exe steam://...`, disk space on several drives.
- Artwork URLs for recent games, which may only exist under the newer `store_item_assets` paths.

## Layout

```
cmd/sunlight          CLI: serve, agent, pair, clients
internal/vdf          text and binary KeyValues parsers
internal/steam        libraries, manifests, owned games, appinfo, launchers, tracker, store
internal/catalog      store-agnostic model and Store interface (GOG/Epic later)
internal/api          HTTP handlers, SSE, LAN filter, admin API
internal/auth         pairing and tokens
internal/tlscert      self-signed certificate
internal/agent        sidecar <-> agent protocol
internal/mdns         _moonshine._tcp advertisement
internal/events       pub/sub for SSE
internal/service      signals / Windows service
internal/sysinfo      disk usage
deploy/               docker-compose example, steam-headless init script
```
