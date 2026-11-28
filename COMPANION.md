# Sunlight: design notes

Sunlight is the Moonshine companion (formerly "Moonshine Companion"). Status: implementation started on 2026-11-28, Linux and Windows. Step 1 (Steam MVP, server side) is implemented in Go and covered by unit tests, but has not run against a real Steam client yet. See [README.md](README.md) for usage and the list of things to verify. These notes were moved here from the Moonshine iOS repo.

## Goal

A small service running next to Sunshine on the gaming PC. It aggregates game stores (Steam first, then GOG and Epic) and exposes them to Moonshine (iOS, later macOS) so the app can:

- show installed games and games that can be installed (owned but not installed);
- install a game in one click without starting a stream;
- show a progress bar (downloaded size, speed, remaining time);
- uninstall, update, and keep the Sunshine app list in sync.

## Target environment

Nover's PC runs **steam-headless**: a Linux Docker image that bundles Steam, a virtual desktop and Sunshine. Consequences:

- Linux (steam-headless) and Windows from the first version. Platform-specific code (Steam paths, sending `steam://` commands, service install) stays behind small interfaces.
- Steam runs inside the container, so the companion must be able to reach the Steam process and its library files. Two options:
  1. **Inside the steam-headless container** (a startup script that launches the binary). Direct access to `steam` and the files, but tied to the image's update cycle.
  2. **Sidecar container** sharing the Steam home and the game library volumes (and, for installs, a way to send commands to the Steam client, see below). Cleaner to deploy and update, recommended if the commands can be forwarded.
- Ship as a single static binary (Go or Rust) plus a small Docker image.

## Data sources

### Steam (MVP)

- **Installed games**: `steamapps/libraryfolders.vdf` lists the libraries; each `steamapps/appmanifest_<appid>.acf` gives name, size, install dir and state.
- **Owned games**: Steam Web API `IPlayerService/GetOwnedGames` (needs a Steam Web API key and the SteamID64), or the local `userdata/<id>/config/localconfig.vdf` and the client's app cache as a fallback without a key.
- **Artwork**: public Steam CDN by appid (`library_600x900`, `library_hero`, `logo`), no key. The companion returns appids so Moonshine can use them directly; SteamGridDB stays as a fallback.
- **Install**: `steam steam://install/<appid>` sent to the running client (requires the client to be logged in, which is already the case in steam-headless). `steamcmd` is an alternative but needs its own login and Steam Guard, so it is a fallback only.
- **Progress**: the appmanifest fields `BytesDownloaded` / `BytesToDownload` and `StateFlags` are updated during downloads; `logs/content_log.txt` also reports state changes. Poll every second or so while a download is active.
- **Uninstall**: `steam://uninstall/<appid>` (asks for confirmation in the client UI, to check) or remove files plus manifest (riskier).

### GOG and Epic (phase 2)

- Use the tools Heroic relies on: `gogdl` for GOG and `legendary` for Epic. Both list owned games, install, report progress on stdout and handle auth with stored tokens.
- Auth is the hard part: the first login needs a browser flow. The companion could expose the login URL to Moonshine and accept the returned code, or require a one-time login from the steam-headless desktop.
- Launching non-Steam games through Sunshine: add an entry to Sunshine's `apps.json` (or via the Sunshine API) pointing to the launch command.

### Metadata (optional)

- IGDB (Twitch app credentials) for summaries, genres, release dates, ratings. Better done in the companion than in the app because of the client secret.

## API sketch (HTTP + JSON, LAN only)

```
GET  /v1/games                 # all games: store, id, name, installed, size, artwork urls
GET  /v1/games/{store}/{id}    # details
POST /v1/games/{store}/{id}/install
POST /v1/games/{store}/{id}/uninstall
GET  /v1/downloads             # active and queued downloads with progress
GET  /v1/events                # Server-Sent Events: progress, install finished, library changed
GET  /v1/system                # free disk space per library, companion version
```

Implemented as sketched, plus the public endpoints `GET /v1/info`, `POST /v1/pair` and `GET /v1/pair/{id}`. The server listens on port 47900, clear of Sunshine's ports. Full reference in the README.

SSE is enough for progress (simpler than WebSockets, works well with URLSession).

## Security

The API can install software, so it must not be open:

- Pairing like Sunshine: Moonshine shows a PIN, the companion's web UI or logs confirm it, then a long-lived token is issued and stored in the iOS Keychain.
- HTTPS with a self-signed certificate pinned on first pairing (same model as Moonlight/Sunshine).
- Bind to the LAN only by default.

Implemented this way:

- Moonshine generates the PIN and calls `POST /v1/pair`. The PC owner confirms it with `sunlight pair approve <PIN>`, through a separate admin listener on 127.0.0.1 guarded by a random token in the data directory. Moonshine polls `GET /v1/pair/{id}` and gets a 256-bit token once. Only SHA-256 hashes are stored, and `sunlight clients revoke` removes a device. A web UI for approval can come later.
- A P-256 self-signed certificate is generated on first run. Its SHA-256 fingerprint is returned by `/v1/info` and the pairing responses, published in mDNS (`fp=`) and logged, for pinning.
- "LAN only" is a filter on the peer address (loopback, RFC 1918, ULA, link-local), not a bind address, because the bind address is fragile in Docker. `--allow-cidr` adds networks such as Tailscale, and `--allow-any` disables the filter.

## Discovery

- Advertise via mDNS/Bonjour (`_moonshine._tcp`), so Moonshine can match a companion to an already paired Sunshine host (same IP or a host id).
- Manual address as a fallback, like for Sunshine.

Implemented: the instance name is the PC name, with TXT records `id` (Sunlight server id), `fp` (certificate fingerprint), `api`, `version`, `stores` and `sunshine_id`. The last one is Sunshine's `uniqueid` read from `sunshine_state.json`, so Moonshine can match the companion to a paired Sunshine host even when the IPs differ. Requires host networking in Docker.

## Moonshine side (iOS)

- Library shows a merged view: installed (playable), installable (greyed, with an Install button), downloading (progress bar on the cover).
- Install, cancel and uninstall available from the game page with the controller, without a stream.
- Optional notification when a download finishes (background refresh is limited on iOS, so mostly while the app is open).
- Without a companion, everything keeps working as today (Sunshine app list only).

## Plan

1. MVP Steam on steam-headless: list installed and owned games, install with progress, SSE, token pairing.
2. Moonshine integration: merged library, progress on covers, install button.
3. Sunshine apps sync for newly installed games.
4. GOG and Epic through gogdl and legendary.
5. Polish Windows packaging (service install, installer).

## Open questions and decisions (2026-11-28)

- **Can a sidecar send `steam://` commands to the client in steam-headless?** Decision: yes, through a small agent. The sidecar exports its binary to a volume shared with steam-headless (`/run/sunlight`). A steam-headless init script runs `sunlight agent` there, as the Steam user, with the desktop `DISPLAY`. The agent listens on a Unix socket in the same volume and runs `steam <uri>` next to the client, which is the normal way to hand a URI to a running client. It only accepts `steam://install|uninstall/<appid>` and never runs commands that come from the socket. The socket's file permissions control access. Tested between two Linux containers with a fake `steam` command. Fallbacks: the `exec` mode, when Sunlight runs inside the container or on a desktop, and an experimental `pipe` mode that writes the URI to `~/.steam/steam.pipe`. The `pipe` mode needs no agent, but that pipe's format is undocumented: Valve's devkit tools write `devkit-1 steam://devkit-1/<token>/<cmd>` lines and also contain a commented-out bare `steam://...` form. Still to verify: the steam-headless init.d mechanism (path, user), and whether a bare line on the pipe works.
- **Does `steam://install` open a dialog?** Probably yes: the install dialog asks for a library folder and shortcuts. Decision: never assume it is silent. An install is shown as `install_requested` until Steam writes the appmanifest. After 30 s without one, the API adds a hint and publishes `install.attention` so Moonshine can say "confirm on the PC". Requests expire after 15 min. For hands-free installs, an optional `--confirm-cmd` runs a few seconds after the URI (an xdotool command on the steam-headless display; it runs on the agent side when the agent is used). Uninstall follows the same path. Deleting files and the manifest directly was not implemented, because it is too risky. Still to verify: whether the dialogs appear, their window titles, and a working xdotool command. If the dialog cannot be driven reliably, the next option is to write a stub appmanifest (`StateFlags` 1026) and make the client pick it up, or `steamcmd` as a last resort.
- **Steam Web API key?** Decision: optional. With a key (`--steam-api-key` or `--steam-api-key-file`, SteamID64 from `--steam-id` or the most recent login), the owned list is complete. Without a key, or if the API fails, Sunlight falls back to local files: the apps in `localconfig.vdf` of the last login plus installed manifests, named and filtered (tools, redistributables) with the binary `appcache/appinfo.vdf`. That list is partial: games never used on this PC are missing. The source in use is reported in `/v1/system`.

## Still to verify on the real machine

- `steam://install` and `steam://uninstall` through the agent on steam-headless, and through `steam.exe` on Windows.
- How often the appmanifest is rewritten during a download, and the `StateFlags` values seen in each phase. The tracker infers `downloading` from moving byte counters, because the busy bits may not be persisted. If the manifest updates too rarely, `logs/content_log.txt` or the size of `steamapps/downloading/<appid>` can complement it.
- Parsing of a real `appinfo.vdf` (v29). Tests use synthetic files only.
- mDNS discovery from iOS.
- Artwork URLs for recent games, which may only exist under the newer `store_item_assets` paths.
