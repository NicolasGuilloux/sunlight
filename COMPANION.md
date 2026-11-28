# Sunlight: design notes

Sunlight is the Moonshine companion (formerly "Moonshine Companion"). Status: implementation started on 2026-11-28, Linux and Windows. These notes were moved here from the Moonshine iOS repo.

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

SSE is enough for progress (simpler than WebSockets, works well with URLSession).

## Security

The API can install software, so it must not be open:

- Pairing like Sunshine: Moonshine shows a PIN, the companion's web UI or logs confirm it, then a long-lived token is issued and stored in the iOS Keychain.
- HTTPS with a self-signed certificate pinned on first pairing (same model as Moonlight/Sunshine).
- Bind to the LAN only by default.

## Discovery

- Advertise via mDNS/Bonjour (`_moonshine._tcp`), so Moonshine can match a companion to an already paired Sunshine host (same IP or a host id).
- Manual address as a fallback, like for Sunshine.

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

## Open questions

- Can a sidecar container send `steam://` commands to the client running in the steam-headless container, or must the companion run inside it?
- Does `steam://install` start the download silently or open a dialog in the client that needs a click? If a dialog appears, the companion may need to confirm it (xdotool on the virtual display) or use another path.
- Steam Web API key: acceptable to ask the user for one, or only rely on local files?
