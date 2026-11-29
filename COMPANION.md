# Sunlight: design notes

Sunlight is the Moonshine companion (formerly "Moonshine Companion"). Status: implementation started on 2026-11-28, Linux and Windows. Step 1 (Steam MVP, server side) and the provider framework (launch, stop, metadata, SteamGridDB artwork) are implemented in Go and covered by tests, but have not run against a real Steam client or Sunshine yet. See [README.md](README.md) for usage and the list of things to verify. These notes were moved here from the Moonshine iOS repo.

## Goal

A small service running next to Sunshine on the gaming PC. It aggregates game providers (Steam first, then emulators, GOG and Epic) and exposes them to Moonshine (iOS, later macOS) so the app can:

- show installed games and games that can be installed (owned but not installed);
- install a game in one click without starting a stream;
- show a progress bar (downloaded size, speed, remaining time);
- uninstall, update, and keep the Sunshine app list in sync;
- show a game page (description, genres, screenshots, artwork) and launch or stop the game.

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

**IPv4 next to an exclusive avahi (2026-11-28).** On the TrueNAS box, Sunlight answered only over IPv6. hashicorp/mdns opened its IPv4 socket with `net.ListenMulticastUDP`, which sets only `SO_REUSEADDR` and silently skipped IPv4 when the bind failed. The host's avahi runs with `disallow-other-stacks=yes`, which binds `0.0.0.0:5353` without `SO_REUSEADDR`. A test bind with `SO_REUSEADDR`, `SO_REUSEPORT` or both failed, so socket options alone could not fix it. Decisions:
- **Publish through avahi when it is there.** A host that runs avahi expects services to be published through it. Avahi answers on the families and interfaces it serves, handles name conflicts and keeps answering when another program could not bind. Sunlight uses avahi's D-Bus API (EntryGroup) with the pure-Go godbus library, so the binary stays static and cgo-free. It renames the service on a collision and publishes again when avahi restarts. When there is no avahi on the bus, it logs one info line and moves on.
- **Otherwise, a built-in responder that shares the port.** It replaces hashicorp's server (its record generation is kept): wildcard sockets with `SO_REUSEADDR` + `SO_REUSEPORT` (`SO_REUSEADDR` on Windows, as before), the groups joined on each LAN interface, and replies on the interface the query came in on. It handles unicast-response questions, legacy unicast queries (port other than 5353: ID and question echoed, TTL 10 s) and known-answer suppression, announces at start and says goodbye at stop. Instance names are matched in their wire form, case-insensitively. hashicorp compared raw strings, so a name with a space ("Gaming PC") could be browsed but never resolved.
- **steam-headless runs its own D-Bus.** Inside the container, the system bus is the container's, without avahi. Reaching the host's avahi needs the host's `/run/dbus` mounted into the container and `DBUS_SYSTEM_BUS_ADDRESS` set on the unit (README, mDNS). Until then, Sunlight on TrueNAS stays IPv6-only and logs why.

## Moonshine side (iOS)

- Library shows a merged view: installed (playable), installable (greyed, with an Install button), downloading (progress bar on the cover).
- Install, cancel and uninstall available from the game page with the controller, without a stream.
- Optional notification when a download finishes (background refresh is limited on iOS, so mostly while the app is open).
- Without a companion, everything keeps working as today (Sunshine app list only).

## Plan

1. MVP Steam on steam-headless: list installed and owned games, install with progress, SSE, token pairing.
2. Moonshine integration: merged library, progress on covers, install button.
3. Sunshine apps sync for newly installed games. Partly replaced by the generic `Sunlight` app: Moonshine queues a game, then streams that app, whose command `sunlight launch` starts it.
   - Providers (done): provider interface with optional capabilities, Steam launch/stop through Sunshine, Steam store metadata, SteamGridDB artwork for every provider. Next providers: emulators (RetroArch and standalone emulators, ROM folders).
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

## Providers (2026-11-28)

A *provider* is a module that offers games: Steam today, emulators and other stores next. Decisions:

- **Interface.** A provider only has to list its games (`ID`, `Name`, `Games`, `Game`, `Status`). Launching, installing and metadata are optional interfaces (`Launcher`, `Installer`, `MetadataSource`), and the capabilities the API reports come from the interfaces a provider implements, so they can never disagree with the code. `catalog.Store` became `provider.Provider`, and the JSON field `store` became `provider` (API version 2; Moonshine did not consume the API yet).
- **Launch runs where Sunshine runs.** Sunshine starts a stream by running an app's command, inside steam-headless, next to the display and the Steam client, while the server may be a sidecar in another PID namespace. So a provider does not start games: it returns a *launch plan* (command, environment, how to follow the game), and `sunlight launch`, run by Sunshine, executes it. The plan comes from the server over a control socket in the shared volume (`/run/sunlight/control.sock`), so the provider configuration lives in one place. This does not break the agent's rule (never run commands received over a socket): here the client asks the server, which is the configured authority, and the commands come from the server's configuration and the provider, never from a LAN client.
- **Session lifetime = runner lifetime.** `sunlight launch` blocks while the game runs, so Sunshine ends the stream when the game exits and terminates the runner when the user quits; the runner then stops the game. For Steam, the launch command returns at once, so the runner follows the game processes: Steam's `reaper SteamLaunch AppId=<appid>` and its descendants on Linux, the `Apps\<appid>\Running` registry value and the processes under the install folder on Windows. Stop = SIGTERM (`taskkill` on Windows), then kill after 10 s. `sunlight stop` as Sunshine's undo command covers runners killed without warning; their session is kept as `orphaned` until then.
- **Launching from Moonshine** without one Sunshine app per game: `POST /v1/games/{provider}/{id}/launch` queues the game for 2 minutes, and Moonshine starts a stream of the generic `Sunlight` app, whose command (`sunlight launch` without arguments) takes the queued game. Per-game Sunshine apps (`sunlight launch steam 570`) work too.
- **Sunshine variables.** Every `SUNSHINE_*` variable reaches the provider's `LaunchPlan` (parsed: client width, height, fps, HDR, audio...). Steam starts games itself, so they do not inherit the runner's environment: the only way to pass the stream parameters to a Steam game is launch arguments (`--steam-launch-args "-w {width} -h {height}"`, `steam -applaunch`). Process providers (emulators) get them in the environment too. Fullscreen is a per-game setting for Steam games; emulator providers will pass their fullscreen flag.
- **Metadata** comes from the provider (Steam: the public store `appdetails` API, no key, cached 7 days per language, stale copy served when the store fails). IGDB stays the option for providers without a metadata source (emulators), behind the same `MetadataSource` interface.
- **Artwork.** Providers give their own artwork (Steam CDN). SteamGridDB, with an optional key, is shared by every provider: the registry adds it by Steam app id when the game has one, by name search otherwise. It wins by default (`--artwork-prefer`), the provider's artwork fills the gaps. Lists never wait for SteamGridDB: known artwork comes from a disk cache, unknown games are fetched one at a time in the background (`artwork.updated` event), and the game endpoint resolves synchronously. Only static, non-NSFW, non-humor assets are requested.
- **Install** stays optional (`Installer`): Steam has it, emulators will not.

Still to verify for launching: see "What still needs a real PC" in the README.

## Categories, tags, service and web UI (2026-11-28)

- **Categories and tags are provider data.** Every game carries `categories` (what the game is) and `tags` (what it offers, or how the user sorted it), so filters work the same for every provider. For Steam, categories are the store genres; tags are the store "categories" (features: Single-player, Full controller support...) plus the user's collections. In the store details, the old `details.categories` became `details.features`, to avoid two meanings of "category".
- **Steam collections** are read locally, no key: `cloud-storage-namespace-1.json` (current client; `favorite` and `hidden` become `Favorites` and `Hidden`, dynamic collections are skipped because they are saved filters that would need the client's filter engine), falling back to `sharedconfig.vdf` tags (older clients). Re-read when the file's mtime changes.
- **Store data arrives in the background.** Labels need the store details of every owned game, so a queue fetches the missing ones, installed games first, one every 1.5 s (the store limits to roughly 200 requests per 5 minutes), pausing 5 minutes on 429/403. The queue shares the details cache, so the game page and the labels never fetch twice. Labels use the server language (`--language`): they are used for filters, which must be stable across clients. `metadata.updated` tells clients when a game gained labels.
- **Service of the Steam user, not a system service.** The server must read the user's Steam folders and registry and reach the user's client, so `sunlight service install` installs a systemd *user* unit (with `loginctl enable-linger` for boot without login) or a Windows *logon* scheduled task. A Windows service was ruled out: session 0 and another account. The task cannot hide its console by itself, so the binary calls `FreeConsole` when started with `--hide-console`, and logs go to a file (rotated at 10 MB). In Docker, the restart policy is enough.
- **Web UI on the same listener.** One port, one certificate, the same LAN filter. Authentication is separate from device pairing: a single admin password (PBKDF2-SHA256, 600,000 iterations, stdlib only), generated on the first start when not configured and printed once, resettable from the PC through the local admin API (`sunlight web reset-password`). Sessions are random cookies (`HttpOnly`, `Secure`, `SameSite=Strict`, 7 days idle), unsafe methods also need a per-session CSRF header, and logins lock for 10 minutes after 5 failures in 10 minutes. The web session can call every `/v1` endpoint Moonshine uses, plus `/v1/manage/*` (pairing approval, device revocation, logs, redacted settings), which bearer tokens cannot: a paired phone must not be able to pair other devices.
- **No build step for the UI.** Plain HTML, CSS and JavaScript embedded with `go:embed`, a strict CSP (`script-src 'self'`, no inline code), the DOM built with `createElement` only (game names and descriptions come from outside, so no `innerHTML`). Images and trailers load from the Steam and SteamGridDB CDNs (`img-src https:`).

## Manual games, custom providers, Lichii and MCP (2026-11-28)

- **Declarative providers instead of plugins.** Emulators differ mostly in data: where the files are, which extensions, which command. So a custom provider is a JSON definition (`<data-dir>/providers/<id>.json`) interpreted by one generic provider (`internal/custom`): folder scans, games listed by hand, a command template, labels, artwork. No code is loaded at run time, which keeps the single static binary and lets the web UI and an AI assistant write providers safely through validation (unknown fields rejected, placeholders checked, absolute paths, regexes compiled). Manual games are the `custom` provider, always present.
- **Types add knowledge a definition cannot hold.** A type (`"type": "lichii"`) fills the fields the user left empty (executable, folders from the emulator's own config, extensions, command) and adds hooks (play time, status). The saved file keeps only what the user set, so a later Sunlight with better defaults improves existing definitions. A type is auto-detected (unsaved) while no definition of it is saved.
- **Lichii** is the user's emulator (Eden fork for Switch and Switch 2, an AppImage in `~/Applications`). Defaults copy what the user's Sunshine sync script did: the folders of `qt-config.ini`, base games only (updates and DLC skipped by name and `[vN]`), cleaned names, `-f -g <file>`, and the grid art Steam ROM Manager made for the same file through Steam shortcuts (`shortcuts.vdf`). Play time comes from Lichii's `playtime.bin` by the title id in the file name.
- **Overrides by id.** An entry in `games` with the id of a scanned game completes it (name, labels, artwork, command) instead of adding a second game; hiding a scanned game writes its id in `hidden`. The web UI's Edit and Hide on scanned games use exactly that, so everything stays in the one file.
- **Process games are stopped as a group.** Emulators fork (AppImage runtime, wrapper scripts), so a process game runs in its own process group and Stop signals the group; the group id is recorded in the session so an orphaned session can still be stopped.
- **Local artwork** paths never reach clients: the API replaces them with `/v1/games/{provider}/{id}/artwork/{kind}` and serves only image files, behind the same authentication.
- **MCP, not a bespoke assistant API.** The server speaks MCP (JSON-RPC, Streamable HTTP with JSON responses, no SSE stream needed) on `/mcp`, with its own tokens (created in the web UI, hashed, revocable) because an assistant is an admin, not a paired device. For assistants that start servers as commands, `sunlight mcp` bridges stdio to the local admin listener (no token, works over SSH) or to a remote `/mcp` with certificate fingerprint pinning (the certificate is self-signed). Tools return structured content plus a readable text, errors as tool results the model can act on, and `preview_provider` lets the assistant check a definition (games found, warnings, expanded commands) before `save_provider`. The format reference and examples are a tool (`provider_format`) rather than a long instructions string.
- **Trust.** A provider runs commands as the Steam user, so writing providers is an admin action: only the web session, MCP tokens and the local admin listener can do it, never a device token.

## Service keys in the web UI, metadata for non-Steam games (2026-11-28)

- **Keys editable at run time.** SteamGridDB and IGDB keys can be set from Settings (or MCP `set_service_keys`) and apply without a restart: the SteamGridDB client and the IGDB source read them on every request, and the registry ignores a source that has no key (`Enabled()`). They are saved in `settings.json` (0600) because a web UI that cannot persist them is useless; a flag or environment value still wins, so a deployment configured by files stays authoritative. New keys are checked against the service before saving (a SteamGridDB search, a Twitch token), so a typo is reported where it was typed, not as silent missing artwork.
- **IGDB for metadata, the Steam store for free.** Emulated and hand-added games had only what the user typed. IGDB (Twitch app credentials, free) covers every platform, Switch and Switch 2 included, with developers and publishers, dates, ratings, screenshots and YouTube videos. ScreenScraper and TheGamesDB were set aside (account or key approval, ROM-hash oriented), RAWG for its weaker console data. The Steam store needs no key and has localized texts, so it is tried first, but only on an exact name (or `steam_appid`): its fuzzy search would happily return another game.
- **Strict matching over coverage.** A wrong description is worse than none. Names match on the same words (case, accents, punctuation and stopwords ignored); one missing word is tolerated for titles of three words or more ("Zelda Echoes of Wisdom"), never a number (a sequel). The platform breaks ties. `igdb_id` / `steam_appid` fix the rest.
- **Same pipeline as artwork.** A `MetadataEnricher` in the registry, used for providers without metadata or with partial metadata (custom providers say so with `PartialMetadata()`); never for Steam games. Lists use the cache only and queue unknown games (one lookup every 1.5 s, because the Steam store budget is shared with the Steam provider; paused 5 minutes on 429); the game page resolves synchronously. Results are cached per source, game and language, 30 days, misses 7 days. Labels are applied before filtering, so a category from IGDB filters like a Steam one.
- **Merge order.** What the user typed, then the Steam store, then IGDB, field by field. IGDB genres and game modes are translated (French and English tables) so they read and merge like the Steam store labels of the same language ("Indie" → "Indépendant"). Source artwork (IGDB cover, Steam CDN) only fills what SteamGridDB and the provider leave empty.

## MCP over plain HTTP (2026-11-28)

- **Why a second listener.** MCP clients connect over Streamable HTTP and validate TLS certificates normally; none of them can pin the self-signed certificate of the main port, so `https://pc:47900/mcp` was unusable without the `sunlight mcp` bridge. A separate plain HTTP listener (`--mcp-listen`, default `:47901`) serves only `/mcp`, so `claude mcp add --transport http ... http://pc:47901/mcp --header "Authorization: Bearer ..."` works directly.
- **What it accepts.** Only MCP tokens: no web session (its cookie is `Secure`, never sent over HTTP anyway), no device token, no other API. Same LAN filter as the main port. Requests carrying an `Origin` header for another host are refused, so a web page cannot reach it through DNS rebinding (it would also lack the token).
- **Trade-off.** The bearer token crosses the LAN unencrypted. Acceptable on a home LAN for an admin tool, stated in the UI and the README, and the encrypted paths stay available (stdio bridge over SSH or with fingerprint pinning; HTTPS `/mcp`). `--mcp-listen ""` turns the HTTP listener off.

## Server features for the Moonshine apps (2026-11-28)

The iOS and macOS apps showed greyed placeholders for what needs the PC. These decisions cover the server side of them.

- **Additions without a version bump.** Two clients integrate API version 2 while it grows, so every change is additive (new endpoints, optional fields, event types) and `api_version` stays 2: it changes only when something is renamed or removed. `/v1/info` lists the additions in `features`, which clients test before using one. Download actions get capability flags like the others, derived from the interfaces a provider implements, so a client can grey out what a provider cannot do.
- **Cancel = drop the request, or uninstall the partial download.** A request Steam has not picked up (`install_requested`, no manifest) is only Sunlight's state, so cancelling forgets it at once. Once Steam downloads, the only documented way to stop it from outside the client is `steam://uninstall/<appid>`, which removes the partial files; it may show the same confirmation dialog as an uninstall (`--confirm-cmd` applies). `install.cancelled` is sent when the manifest disappears. Cancelling the *update* of an installed game is refused (`409 busy`): it would uninstall the game.
- **No guessing for pause, update and library choice.** Steam has no documented URI to pause or resume a download, to start an update or to pick the library of an install (the install dialog asks). The endpoints and capability flags exist (`pause`, `update`, `install_library`), Steam does not implement them, and they answer `501 not_supported` until it can be done reliably on a real client.
- **A device can unpair itself, and only itself.** `DELETE /v1/pair` revokes the bearer token that is sent, so "Forget this PC" in Moonshine also cleans the server's list. It never takes a client id: revoking another device stays with the owner (CLI, web UI), as before.
- **Release dates for sorting and display.** The display string (`release_date`) stays as the source wrote it, localized. Clients also need a value they can sort and format, so `release_date_iso` (`YYYY-MM-DD`, or `YYYY-MM` / `YYYY` when partial) and `release_year` are added. IGDB gives a timestamp; the Steam store gives a localized string, which is parsed with the month names of the store's main languages. An ambiguous `05/06/2020` gives only the year, and "Coming soon" nothing: a wrong date is worse than none. The fields are computed when a game is served, so details already in the cache get them too.
- **Play history on the PC.** Both apps kept "last played" and play time on the device, so a game played from the iPhone looked never played on the Mac. Every launch goes through `sunlight launch`, so the server sees each session start and end: it keeps a summary per game (last session, its length, total, count) and the last 200 sessions in `activity.json`. A session counts from 30 s and only when it exited or was stopped (a failed launch or a replaced orphan does not), like the Mac app's rule. Steam's own play time stays authoritative for Steam games because it already includes these sessions; the history fills `last_played` when it is more recent and `playtime_minutes` when the provider has none (emulators, games added by hand). The Home tab's "most recently played first" and the Mac's "Recent" sort are `sort=recent` on the server, and "never launched" is `played=false`.
- **Favorites and hidden games are server marks.** They are the user's view of the library, so they belong with the library, not with one device. Stored in `marks.json` as three states (unset, true, false): unset keeps the provider's value, which for Steam is the built-in Favorites and Hidden collections, so existing Steam marks show up at once; a mark set from Moonshine or the web UI then wins. Sunlight never writes Steam's collection files (undocumented format, synced by Steam Cloud). Hidden games stay in the default list (`hidden: true`) so older clients see no change; `hidden=false` filters them out.
- **Disk space per disk, not per library.** Libraries often share a disk (two Steam folders on the same drive), and adding their free space would count it twice. Each library now carries `disk_id` (device number, Windows volume) and `used_bytes` (its games), and `GET /v1/libraries` lists each disk once with its totals: what the "Disk Space" bar of the Mac host panel and the iOS Downloads tab need, without the owned-games work `/v1/system` does.
- **Launch requests the client controls.** The apps let the user cancel a launch and choose how long to wait ("Give up launching after"). A queued launch left behind would start the wrong game at the next stream of the `Sunlight` app, so `DELETE .../launch` drops it, and the launch body takes `timeout_seconds` (10 s to 10 min). The launch answer lists the other running sessions, because Sunshine resumes a running app instead of starting a new one: the client must quit it first (the iOS app already does this through Sunshine).
- **Pairing failures say why, revocation is immediate.** `GET /v1/pair/{id}` keeps answering `404` for a request that is gone, so existing clients work unchanged, but the error code now tells a refusal on the PC (`pair_denied`) from a timeout (`pair_expired`) and an unknown id (`pair_not_found`); denied and expired ids are kept in memory for an hour for that. Revoking a device closes its open event streams at once: a long-lived SSE connection would otherwise keep pushing events to a device that is no longer trusted, and the reconnect gets the `401` that tells the app to pair again.
- **A client can withdraw its pairing request.** `DELETE /v1/pair/{id}` is public like `GET /v1/pair/{id}`: the 128-bit request id, known only to the client that made the request, is the authorization. It only removes a request still waiting; an approved one stays until its token is fetched or it expires, so it cannot be used to make a request vanish after the owner acted on it.

## Sunshine pairing (2026-11-28)

A device that already streams from this PC is paired with Sunshine. Asking for a second PIN for the companion was redundant, so Sunlight reuses Sunshine's pairing. PIN pairing and bearer tokens stay as the fallback, and everything is additive (`features: sunshine_pairing`).

- **Serve Sunshine's certificate (chosen by Nicolas).** Moonlight pinned Sunshine's server certificate when it paired. If Sunlight presents the same certificate, the client can check Sunlight with the pin it already trusts, with no new fingerprint to show or confirm. Sunlight reads Sunshine's `cert` / `pkey` (defaults `credentials/cacert.pem` and `credentials/cakey.pem` in Sunshine's config directory) and reloads them when they change. `--tls-from-sunshine auto|on|off`: `auto` falls back to Sunlight's own certificate when Sunshine's cannot be read (another user, Windows ACLs), so nothing breaks. The cost is that the fingerprint changes once when a host switches to Sunshine's certificate, so PIN-paired devices pair again.
- **Client certificates, compared byte for byte.** The TLS server requests a client certificate without requiring one (`RequestClientCert`), so browsers and token clients are unaffected. It does no chain verification: Moonlight's client certificates are self-signed, and Sunshine itself trusts exactly the certificates in its list. The leaf's DER is compared with the PEM certificates in `sunshine_state.json`, and a certificate that is not listed is ignored, so a request falls back to the token instead of failing. Identity `sunshine:<uuid>`, with the name given in Sunshine; old-format entries (no uuid) get `legacy-<hash of the certificate>`, stable across reads.
- **Sunshine is the authority, read-only.** Sunlight never writes Sunshine's files. It re-reads `sunshine_state.json` when its size or mtime changes (checked on each request and every 2 s, plus a full read every 30 s). Devices removed or disabled (`"enabled": "false"`, Sunshine 2025) lose access at once, and their event streams are closed like a revoke. A file caught while Sunshine rewrites it (Boost writes in place) does not parse: the last list is kept until the next change. A missing file means nobody is paired. Unpairing happens in Sunshine: `DELETE /v1/pair` answers `409 sunshine_paired`, the device lists show these devices read-only, and the CLI refuses to revoke them.
- **Formats handled** (from Sunshine's source): `sunshine.conf` lines `name = value` with `#` comments, paths relative to the config directory; config directory from `$XDG_CONFIG_HOME`/`~/.config/sunshine` (Linux, macOS), the Flatpak directory, or `config` next to `sunshine.exe` (Windows: `C:\Program Files\Sunshine\config`); `credentials_file` (web UI login, defaults to `file_state`) is never read. `sunshine_state.json` is Boost property-tree JSON: values are strings (`"enabled": "true"`), and an empty list is `""`. Current format `root.named_devices[{name, cert, uuid, enabled}]`; before v0.21, `root.devices[{uniqueid, certs: [...]}]`.
- **Same rights as a token.** A Sunshine-paired device is a paired device: it reads the library and launches games. It never gets the owner's rights (`/v1/manage`, which needs the web UI login). `GET /v1/me` (`auth: "sunshine" | "token"`) lets the apps show "Connected through Sunshine pairing" and detect a later unpairing (`401`).
- **Clients** (iOS, macOS) use Sunshine auth only when `features` has `sunshine_pairing` and `fingerprint` equals the certificate Moonlight pinned for that host; otherwise, or when `/v1/me` answers `401`, they use the PIN flow. "Forget" stops using the companion locally without calling `DELETE /v1/pair`.
- **Web UI.** The device list endpoint returns Sunshine devices in a separate `sunshine_devices` array, so the current UI is unchanged. Showing them in the UI waits for the web UI work in progress.

## Shortcuts: desktop and Steam Big Picture (2026-11-29)

The apps want to stream the desktop or Steam Big Picture with the same flow as a game (queue, stream the `Sunlight` app, stop), not a separate Sunshine app per entry.

- **A built-in provider, entries that are games.** The `system` provider lists `desktop` and `steam-bigpicture` as game objects, so launch, stop, sessions, events and the activity log need no new code path in the server or in the clients. `kind` tells them apart (`game` or `shortcut`); a missing kind means a game, so older servers read the same. The capabilities are `launch` and `stop` only.
- **Out of the game lists by default.** `/v1/games` and `/v1/categories` keep returning games only, so the library, counts and filters of existing clients do not change; `kind=shortcut` / `kind=all` and `GET /v1/shortcuts` give the shortcuts. `?provider=system` alone returns nothing, consistently with that default.
- **Held sessions.** There is no process to follow: the plan has the new watch kind `hold`, and the runner waits for a stop or for Sunshine to end the stream. The desktop runs nothing. Big Picture runs `steam steam://open/bigpicture` with the same client command as game launches (`steam.exe` on Windows), detached because `steam` becomes the client when none runs; at the end it runs `steam steam://close/bigpicture` without waiting, and never kills Steam. If the user leaves Big Picture on the PC, the session still lasts until the stream ends.
- **Orphans.** `sunlight stop` where the shortcut runs runs the close command. The server, which may run outside the desktop session (sidecar), opens `steam://close/bigpicture` through its Steam launcher (exec or agent), so the agent's allowlist now takes `steam://open/bigpicture` and `steam://close/bigpicture`; the confirm command still only runs for install and uninstall. An orphaned desktop session just ends.
- **Not play time.** Streaming the desktop for an hour is not playing a game, so shortcuts get no `last_played`, `playtime_minutes` or `activity`, and do not show up in "recently played" or `sort=playtime`. Their sessions stay in `/v1/activity`, which is a log of what was streamed.
- **Big Picture needs Steam.** It is listed only when the Steam provider runs, meaning a Steam root was found and `--steam` is not `false`. Before this, Steam was required: Sunlight did not start without a Steam root, so Big Picture was always listed. Now a PC with no Steam installation (and no `--steam-root`) starts with a warning and has no Steam provider, so it gets custom providers and the desktop shortcut only. An explicit `--steam-root` that is not a Steam root still fails at start.
- **No guessed artwork.** SteamGridDB and IGDB look games up by name; "Desktop" or "Bureau" would match unrelated games, and Big Picture has no Steam app id. Shortcuts get no shared artwork or metadata; the apps draw their own icons.
- **Localized name, stable id.** The desktop is named from `--language` (`Bureau` in French, `Desktop` otherwise); clients key on the id.

## Provider prompts and Steam library choice (2026-11-29)

Some operations need one decision from the user in the middle (where to install a game, confirm an overwrite). The person at the phone or TV is the one who should answer, not a dialog on a PC nobody looks at.

- **One generic mechanism.** `internal/prompt` holds the prompts; the registry gives every provider that wants one a `Prompter` (`Open` returns a ticket, `Ask` blocks). Providers do not know about HTTP, SSE or MCP, and the clients render every prompt the same way: a `choice` with options, or a `confirm` with the options `ok` and `cancel` (labels from `--language`).
- **First answer wins.** Several devices can show the same prompt. The first valid answer closes it; later answers get `409 prompt_closed` with the prompt, so a client can show what was chosen. A disabled or unknown option is `400 invalid_option` and leaves the prompt open.
- **Cancel and expiry abort.** `POST /cancel`, the 10-minute expiry and cancelling the operation (`POST /v1/downloads/{id}/cancel`) all end the same way: the operation stops and the download sends `install.cancelled`. Answering `cancel` to a confirm prompt is an answer (state `answered`); the provider decides what it means.
- **Events carry the whole prompt.** `prompt.created` sends `{"prompt": {...}}` so a client can show it without a second request; `prompt.closed` sends `{id, state, answer?}`. The SSE snapshot lists the open prompts, so a client that reconnects does not miss one. Closed prompts stay readable for an hour, then `404`.
- **Same auth as the rest of the API.** Device tokens, Sunshine-paired devices and the web session (with CSRF) can list and answer; anonymous requests get `401`. The MCP tools `list_prompts` and `answer_prompt` let an agent answer too.
- **Feature flag.** `/v1/info` lists `prompts` when the server has a prompt manager (always in `sunlight serve`), so clients can hide the UI on older servers.
- **Steam: ask only when it matters.** The prompt appears only when the game is not installed, no `library` was given, and Steam has several usable libraries. One option per library, with the free space; a library where the estimated size does not fit is disabled with the reason. The recommended option is Steam's own default (`LastInstallFolderIndex` in the user's localconfig, which is also what Steam's dialog preselects), else the library with the most free space.
- **Size estimate.** The size comes from the depots in `appinfo.vdf` (the public manifest size, else `maxsize`) for the PC's OS, falling back to Windows depots on Linux (Proton), without language or low-violence depots. It is an estimate: it only disables an option when the game clearly does not fit.
- **No dialog driving by default.** Steam's install dialog waits for a click on the PC; on steam-headless it stayed open for half an hour. Driving it with xdotool depends on the window layout, the language and the Steam version, needs input tools in the container, and clicks blindly on a display someone may be streaming. The candidate is a stub `appmanifest` (StateFlags 1026, update required) written into the chosen library, then `steam://install`, which Steam treats as an update of a known app and starts with no dialog.
- **Behind a flag until verified.** `--steam-library-install manifest` enables the stub path; the default `off` keeps the old behavior (Steam's dialog) and `install_library` false. The running client may only read manifests at startup; this is not verified on the real PC yet. A stub that Steam has not touched is removed when the request is cancelled or expires, and a leftover stub is removed when Steam installs the game elsewhere.
