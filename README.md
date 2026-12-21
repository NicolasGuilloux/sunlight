# Sunlight

Companion service for [Moonshine](https://github.com/NicolasGuilloux/moonshine-iOS). It runs next to Sunshine on the gaming PC (Linux or Windows), aggregates game **providers** (Steam first; emulators and other stores next) and lets Moonshine list, install, describe, launch and stop games.

See [COMPANION.md](COMPANION.md) for the design notes and the decisions taken for the open questions.

**Status:** Steam MVP plus the provider framework (launch, stop, metadata, SteamGridDB, tags and categories), games added by hand, declarative providers for emulators (with a built-in Lichii type), an MCP server for AI assistants, a web UI and a user service installer. Running inside steam-headless next to Sunshine; Lichii games listed there with their artwork and play time. Unit-tested, and launch/stop tried end to end in a Linux container with a fake Steam client; **not yet tried against a real Steam client or Sunshine**. See [What still needs a real PC](#what-still-needs-a-real-pc).

## Features

- **Providers**: each source of games is a module that lists its games and declares what else it supports: launching (and so stopping), installing, metadata. Steam supports all of them. `GET /v1/providers` lists them with their capabilities. See [Providers](#providers).
- Games start **through Sunshine**: a Sunshine app runs `sunlight launch`, which starts the game next to the display, follows it, and stops it when the stream is closed. Sunshine's stream parameters (client resolution, fps, HDR...) reach the provider, which can adapt the command line.
- **Game ready signal**: `game.ready` says when the launched game is actually on screen, detected rather than timed: the game's window in full screen (the default), a window title, a reference image of a menu, a log line or a command, set per provider and per game. Clients keep a loading screen over the stream while the desktop, Steam and launchers show. See [Game ready](#game-ready).
- **Shortcuts**: stream the **desktop**, or **Steam Big Picture**, from the same launch flow as a game (built-in `system` provider). See [Shortcuts](#shortcuts).
- **Prompts**: a provider can ask the user a question during an operation (which Steam library to install a game into), answered from any client, the web session or an AI assistant. See [Prompts](#prompts).
- **Games added by hand** (a name and a command) and **custom providers**: a JSON definition scans folders of ROMs and starts each file with an emulator command. See [Manual games and custom providers](#manual-games-and-custom-providers).
- **Lichii** (Nintendo Switch and Switch 2 emulator) out of the box: AppImage, game folders and play time are read from Lichii's own files. See [Lichii](#lichii).
- **MCP server** so an AI assistant can list and start games, add games, or write a provider for an emulator. See [AI assistants (MCP)](#ai-assistants-mcp).
- **Categories and tags** for every game, to filter the library: Steam categories are the store genres, Steam tags are the store features plus your Steam collections (and Favorites / Hidden). See [Categories and tags](#categories-and-tags).
- **Web UI** on the same HTTPS port to run everything remotely: library with filters, game pages, launch / stop / install / uninstall, games added by hand, provider editor with preview, downloads and sessions, device pairing, MCP tokens, system status, logs. See [Web UI](#web-ui).
- **Runs as a service** of the Steam user: `sunlight service install` sets up a systemd user unit on Linux or a logon task on Windows. See [Running as a service](#running-as-a-service).
- Game descriptions, genres, developers, release date, screenshots and trailers from the Steam store (no key, cached, in the client's language).
- Artwork for every provider from [SteamGridDB](https://www.steamgriddb.com/) (optional key, set in the web UI or by flag), by Steam app id or by name, cached and fetched in the background; Steam CDN artwork otherwise.
- **Metadata for games that do not come from Steam** (games added by hand, emulators): description, developers, publishers, release date, rating, screenshots, videos, genres as categories and game modes as tags, from the Steam store (no key, exact name or `steam_appid`) and [IGDB](https://www.igdb.com/) (free Twitch credentials, every platform). See [Artwork and metadata](#artwork-and-metadata).
- Installed Steam games from `libraryfolders.vdf` and `appmanifest_*.acf` (all library folders).
- Owned games from the Steam Web API (`GetOwnedGames`) when a key is configured, otherwise from local files (`localconfig.vdf` of the last login, installed manifests, names and types from the client's binary app cache: `appcache/appinfo/appinfo_*.vdf` on current clients, `appcache/appinfo.vdf` on older ones).
- Install / uninstall through `steam://install/<appid>` and `steam://uninstall/<appid>`.
- Download progress (bytes, percent, smoothed speed, ETA) from the appmanifest counters, and from Steam's content log and staging folder while the client downloads, pushed over Server-Sent Events.
- Pairing with a PIN, long-lived bearer tokens, HTTPS with a self-signed certificate, LAN-only by default.
- mDNS advertisement as `_moonshine._tcp` over IPv4 and IPv6: through the host's avahi when it is reachable over D-Bus, otherwise with a built-in responder that shares UDP 5353 with avahi, mDNSResponder or Windows (see [mDNS](#mdns)).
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
- For [Sunshine pairing](#sunshine-pairing), the sidecar must read Sunshine's config directory (`~/.config/sunshine` of the steam-headless user: `sunshine.conf`, `sunshine_state.json`, `credentials/`). The example mounts the whole steam-headless home read-only, which includes it. If you mount less, add Sunshine's config directory read-only (`/opt/container-data/steam-headless/home/.config/sunshine:/home/default/.config/sunshine:ro`) and point `SUNLIGHT_SUNSHINE_CONFIG` at it if it is elsewhere. Sunlight never writes there.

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

On a desktop, install it as a service of your user: `sunlight service install --launcher exec` (see [Running as a service](#running-as-a-service)).

In a steam-headless container that runs systemd (the current images do), the same command works from the Steam user's shell inside the container: the binary goes to the persistent home (`~/.local/bin/sunlight`), the unit to `~/.config/systemd/user/`, and Sunshine's `Sunlight` app runs `~/.local/bin/sunlight launch`. Emulators installed in that home (for example `~/Applications/Lichii.AppImage`) are found by their provider types.

### NixOS (flake)

The flake gives the package (`packages.<system>.sunlight`, also through `overlays.default`) and a NixOS module, `nixosModules.default`. The module runs Sunlight as a **systemd user service** of the graphical session, like the `services.sunshine` module runs Sunshine, so it runs as the user logged in to Steam. With `services.sunshine` enabled, the module also adds the `Sunlight` app (`sunlight launch`, with `sunlight stop` as undo) to `services.sunshine.applications`.

```nix
{
  inputs.sunlight.url = "github:NicolasGuilloux/sunlight";

  outputs = { nixpkgs, sunlight, ... }: {
    nixosConfigurations.gaming-pc = nixpkgs.lib.nixosSystem {
      system = "x86_64-linux";
      modules = [
        sunlight.nixosModules.default
        {
          services.sunshine = { enable = true; openFirewall = true; capSysAdmin = true; };
          programs.steam.enable = true;
          services.sunlight = {
            enable = true;
            openFirewall = true;                       # 47900 (API, web UI) and 47901 (MCP), TCP
            settings = { name = "Living room"; language = "fr"; };   # `sunlight serve` flags, without `--`
            environmentFile = "/run/secrets/sunlight.env";            # SUNLIGHT_STEAM_API_KEY=..., optional
          };
        }
      ];
    };
  };
}
```

| Option | Default | Purpose |
| --- | --- | --- |
| `services.sunlight.enable` | `false` | Install Sunlight (the `sunlight` command too, for `sunlight pair approve`) and start it with the graphical session. |
| `port`, `mcpPort` | `47900`, `47901` | `--listen` and `--mcp-listen` (`null` disables MCP). `openFirewall` opens both. |
| `settings` | `{ }` | Other `serve` flags. They end up in the Nix store: put keys in `environmentFile`, `~/.config/sunlight/sunlight.env` (read too) or the web UI. |
| `extraArgs`, `autoStart`, `package` | | Extra arguments; start with the session or by hand (`systemctl --user start sunlight`); the package. |
| `sunshine.enable` | `services.sunshine.enable` | Add the Sunshine app and point Sunlight at the `sunshine.conf` the Sunshine module generates. |
| `sunshine.appName`, `sunshine.app` | `Sunlight`, `{ }` | Name of that app (`--sunshine-app`), and extra apps.json fields (`image-path`...). |

What the Sunshine integration changes:

- Sunshine's apps come from Nix (`services.sunshine.applications`): they can no longer be edited in Sunshine's web UI, and Sunlight cannot write apps.json (it has no need to: the app is there). Add your other apps to `services.sunshine.applications.apps`; the list is merged with the Sunlight app.
- `sunshine.conf` is in the Nix store, while Sunshine keeps its certificate and `sunshine_state.json` in `~/.config/sunshine`. The module passes the first with `--sunshine-config` and the second with `SUNLIGHT_SUNSHINE_DIR`, so [Sunshine pairing](#sunshine-pairing), the stream checks and the Sunshine restart (`systemctl --user restart sunshine`) work as elsewhere.
- mDNS goes through avahi, which `services.sunshine` enables with user services publishing: the log shows `backend=avahi`.
- Both are user services: a user unit stops at logout. On a PC that logs in automatically to Steam, that is the session that streams.

`nix flake check` builds the package, evaluates the module next to `services.sunshine`, and evaluates the steam-headless module below against the options it uses. `nix develop` gives Go and make.

### steam-headless, Nix edition (flake)

For a steam-headless image built from NixOS modules (`mkSteamHeadless`, supervisord instead of systemd), `nixosModules.steam-headless` runs Sunlight inside the image, as the desktop user next to Sunshine: supervisord program `sunlight`, data in `~/.config/sunlight`, logs in `~/.cache/log/sunlight.log`. `ENABLE_SUNLIGHT=false` turns it off at run time. It only uses the image's extension points (`container.*`, `supervisor.programs`, `steamHeadless.sunshine.apps`, `steamHeadless.webUi.tabs`, `/usr/bin/sunshine-restart`).

```nix
{
  inputs = {
    steam-headless.url = "<the steam-headless flake>";
    sunlight = {
      url = "github:NicolasGuilloux/sunlight";
      inputs.nixpkgs.follows = "steam-headless/nixpkgs";
    };
  };

  outputs = { steam-headless, sunlight, ... }@inputs: {
    packages.x86_64-linux.default =
      (steam-headless.lib.mkSteamHeadless {
        inherit inputs;
        modules = [
          sunlight.nixosModules.steam-headless
          { steamHeadless.sunlight = { enable = true; settings = { name = "Living room"; language = "fr"; }; }; }
        ];
      }).config.system.build.image;
  };
}
```

| Option (`steamHeadless.sunlight.`) | Default | Purpose |
| --- | --- | --- |
| `enable` | `false` | Install Sunlight and start it with the container (`ENABLE_SUNLIGHT`, `true` by default once enabled). |
| `port`, `mcpPort` | `47900`, `47901` | `--listen` and `--mcp-listen` (`null` disables MCP), exposed by the image. |
| `settings`, `extraArgs`, `package` | `{ }`, `[ ]` | Other `serve` flags (without `--`), extra arguments, the package. Flags end up in the image: put keys in the container environment (`-e SUNLIGHT_STEAM_API_KEY=...`), `~/.config/sunlight/sunlight.env` or the web UI. |
| `sunshineApp.name`, `sunshineApp.extraFields` | `Sunlight`, `{ }` | The Sunshine app that starts games (`--sunshine-app`), and extra apps.json fields. |
| `webUiTab`, `webUiPort` | `true`, `47902` | A "Sunlight" tab in the steam-headless web UI, relayed in plain HTTP on `webUiPort` behind the web UI's authentication. |
| `hostAvahiRelay` | `true` | Reach the host's avahi through a root relay (see mDNS below); `false` connects to `/run/host-dbus` directly. |

- **Sunshine app:** new homes get it from the image's `apps.json` template; on an existing home, the init script `91-configure_sunlight` adds it when no app has that name (previous file: `apps.json.bak-sunlight`).
- **Web UI:** with `SUNLIGHT_WEB_PASSWORD` set (container environment or `sunlight.env`), the tab logs in to Sunlight by itself; otherwise the generated password is printed once in `sunlight.log`.
- **Sunshine restart:** `--sunshine-restart-cmd=/usr/bin/sunshine-restart`, the image's helper (supervisord starts Sunshine again).
- **mDNS:** the container's D-Bus has no avahi. Mount the host's with `-v /run/dbus:/run/host-dbus:ro` (needed on TrueNAS, whose avahi holds port 5353). At start, when `org.freedesktop.Avahi` is on that bus, the init script `91-configure_sunlight` starts the supervisord program `sunlight-avahi-relay`: an `xdg-dbus-proxy` running as root that passes on only the Avahi calls that publish a service, on `/run/sunlight-avahi/bus`. Sunlight publishes through it. The relay is needed because the host's D-Bus refuses users it does not know, and the desktop user (uid 1000) has no account on TrueNAS. Without avahi on the host's bus, nothing changes: Sunlight answers mDNS itself. A `DBUS_SYSTEM_BUS_ADDRESS` set in the environment or `sunlight.env` takes precedence.

### Windows

Run `sunlight-windows-amd64.exe` as the user logged in to Steam. The Steam root comes from `HKCU\Software\Valve\Steam\SteamPath`, and commands go through `steam.exe` (`HKCU\...\SteamExe`). To start it at logon, run `sunlight.exe service install` once from that user's terminal (see [Running as a service](#running-as-a-service)). A real Windows service is not used: it runs in session 0 under another account, where the user's registry hive and Steam client are out of reach.

### mDNS

Sunlight advertises `_moonshine._tcp` (instance = `--name`, TXT `id`, `fp`, `api`, `version`, `providers`, `sunshine_id`) in one of two ways, chosen at startup and shown in the `mdns advertising` log line (`backend=avahi`, or `backend=builtin ipv4=… ipv6=…`):

- **avahi** (Linux): when `org.freedesktop.Avahi` is on the system D-Bus (`DBUS_SYSTEM_BUS_ADDRESS`, default `/run/dbus/system_bus_socket`), the service is published through that avahi, which answers for it on every interface and IP family it serves. Avahi renames the service if the name is taken (`Name #2`), and Sunlight publishes again if avahi restarts. Pure Go, no extra library. When there is no such bus, Sunlight logs one info line and uses the built-in responder.
- **built-in** (everywhere else): Sunlight answers queries itself. Its sockets set `SO_REUSEADDR` and `SO_REUSEPORT` (`SO_REUSEADDR` on Windows) and join `224.0.0.251` / `ff02::fb` on each LAN interface, like other responders do, so they share UDP 5353 with avahi (default settings), macOS mDNSResponder or the Windows resolver.

The built-in responder cannot share the port with an avahi configured with `disallow-other-stacks=yes`, which binds UDP 5353 without `SO_REUSEADDR` so that no other program can. TrueNAS SCALE does this. Sunlight then logs a warning and answers only on the families avahi leaves free: Moonshine clients that look over IPv4 don't see it.

**TrueNAS / steam-headless:** the steam-headless container runs its own D-Bus, without avahi, so Sunlight can't reach the host's avahi by default. To publish through the host's avahi:

1. In the TrueNAS app settings of steam-headless, add a host path storage that mounts the host's D-Bus directory into the container (TrueNAS rewrites the rendered compose file, so don't edit it by hand). Read-only is enough. In compose terms:

   ```yaml
   volumes:
     - /run/dbus:/run/host-dbus:ro
   ```

2. Point Sunlight at it. For the user service, add this line to `~/.config/sunlight/sunlight.env`:

   ```sh
   DBUS_SYSTEM_BUS_ADDRESS=unix:path=/run/host-dbus/system_bus_socket
   ```

   Then run `systemctl --user restart sunlight`. The log then shows `mdns advertising ... backend=avahi`.

The steam-headless Nix edition does both steps by itself once the mount is there (see [its mDNS note](#steam-headless-nix-edition-flake)).

The host's avahi lets any user publish services over D-Bus (its default policy), and the service gets avahi's host name and addresses. With host networking, these are Sunlight's own.

The host's dbus-daemon only accepts users that have an account on the host. It drops any other uid right after authentication, so Sunlight logs `no avahi on the system D-Bus` with `broken pipe` or `EOF`. On TrueNAS, local users start at uid 3000, so the usual container user (uid 1000) is refused. Either run Sunlight under the uid of a host user (`PUID`), or relay the bus from a root process in the container and point `DBUS_SYSTEM_BUS_ADDRESS` at the relay's socket. Sunlight authenticates without naming its uid, so the host's bus sees the relay's:

```sh
umask 000   # the socket must be writable by Sunlight's user
xdg-dbus-proxy unix:path=/run/host-dbus/system_bus_socket /run/sunlight-avahi/bus --filter \
  --call=org.freedesktop.Avahi=org.freedesktop.Avahi.Server.EntryGroupNew@/ \
  --call=org.freedesktop.Avahi=org.freedesktop.Avahi.Server.GetAlternativeServiceName@/ \
  '--call=org.freedesktop.Avahi=org.freedesktop.Avahi.EntryGroup.*@/*' \
  '--broadcast=org.freedesktop.Avahi=org.freedesktop.Avahi.EntryGroup.StateChanged@/*'
```

**steam-headless: notifications over the stream.** At stream start, Plasma shows a speaker popup when Sunshine creates its audio sink, and Steam shows "Controller connected" and "Access Steam features" toasts over the game. [`deploy/steam-headless/stream-notifs.sh`](deploy/steam-headless/stream-notifs.sh), run as the Steam user inside steam-headless, turns them off:

- `kde`: plasmaparc `[General] DefaultOutputDeviceOsd=false`. This stops the speaker OSD that plasma-pa shows when the default output changes. Volume, mute and microphone OSDs stay. The script reloads plasma-pa's kded module so the setting applies at once.
- `steam`: in `userdata/<id>/config/localconfig.vdf`, section `system`. `ControllerConnectNotificationToast=0` stops the controller toast (Settings > Notifications). `EnableSCTenFootOverlayCheckNew=1` ("Use the Big Picture Overlay when using a controller", Settings > In Game) makes the in-game overlay the gamepad one when a controller is connected. That overlay does not show the "Access Steam features" toast. The overlay stays enabled, so the Guide button still opens it. Without a controller, the desktop overlay and its toast stay. Steam rewrites this file while it runs, so the `steam` part refuses to run while the client runs. The steam-headless user may restart that unit but not stop it. So `steam-restart` (the default with `kde`) does three things. It refuses unless Sunshine is free (no stream). It shuts the client down with `steam -shutdown`, as steam-headless' own stop helper does. Then it edits the file in the 5 s before the unit's supervisor starts the client again. Use it when no download is running either.

```sh
stream-notifs.sh apply            # kde + steam-restart; or: apply kde | apply steam-restart
stream-notifs.sh rollback         # restores the previous values the same way
```

Backups: `~/.config/plasmaparc.bak-notifs-20261130` (or `.absent` when the file did not exist) and `localconfig.vdf.bak-notifs-20261130`. The script also saves the previous values of the two Steam keys in `localconfig.vdf.notifs-20261130.prev.json`. Rollback restores only those keys, not the whole file, because Steam keeps updating it. The script leaves Steam's "disable toasts in game" setting alone: Steam syncs it to every client of the account.

## Running as a service

Sunlight must run as the Steam user (it reads the user's library, registry and client), so it installs as a service **of that user**:

```sh
sunlight service install [--print] [serve flags...]   # install, start now and at every logon
sunlight service status
sunlight service uninstall
```

The serve flags given to `install` are checked, then stored in the service command. `--print` shows what would be installed and changes nothing.

- **Linux:** a systemd user unit, `~/.config/systemd/user/sunlight.service`, enabled and started with `systemctl --user`. It also reads `~/.config/sunlight/sunlight.env` (`SUNLIGHT_*=...` lines), a better place for API keys than the command line. It restarts on failure; logs go to the journal (`journalctl --user -u sunlight -f`). A user unit only runs while the user is logged in: run `loginctl enable-linger $USER` to start it at boot.
- **Windows:** a scheduled task `Sunlight`, run at logon as the current user with limited rights (`schtasks /SC ONLOGON /RL LIMITED`), and started right away. The task runs `sunlight.exe serve --hide-console ...`: the console window closes and logs go to `<data-dir>\sunlight.log` (rotated at 10 MB). The task command line is limited to 261 characters: put long settings in environment variables instead of flags.
- **Docker:** not needed, the compose file uses `restart: unless-stopped`.


## Configuration

Every flag has an environment variable: `--steam-api-key` is `SUNLIGHT_STEAM_API_KEY`, and so on. `sunlight serve -h` lists them all.

| Flag | Default | Purpose |
| --- | --- | --- |
| `--listen` | `:47900` | HTTPS address (clear of Sunshine's 47984-48010). |
| `--data-dir` | user config dir + `/sunlight` (`/data` in Docker) | Certificate, `state.json` (server id, paired clients, hashed tokens), `activity.json` (play history), `marks.json` (favorites and hidden games), `overrides.json` (SteamGridDB and IGDB games and artwork chosen per game in the web UI), `admin.json`, `web.json` (hashed web UI password), `mcp.json` (hashed MCP tokens), `settings.json` (service keys set in the web UI, mode 0600), `providers/` (custom provider definitions), `cache/`. |
| `--name` | host name | Name shown in Moonshine and mDNS. |
| `--steam` | `true` | Steam provider: Steam games and the Big Picture shortcut. `false` runs without it (custom providers and the desktop shortcut only). Without `--steam-root`, a PC where no Steam installation is found also runs without it, with a warning. |
| `--steam-root` | auto | Steam root (the folder containing `steamapps`). |
| `--steam-api-key` / `--steam-api-key-file` | | Steam Web API key ([get one](https://steamcommunity.com/dev/apikey)). Enables the complete owned list. |
| `--steam-id` | last login | SteamID64 used with the Web API and to pick the local user. |
| `--path-map` | | `FROM=TO[,FROM=TO]` prefixes to translate library paths. |
| `--launcher` | `auto` | `auto`, `exec`, `pipe` or `agent`. |
| `--steam-cmd` | `steam` / `steam.exe` | Client command for `exec`, and in launch plans (as seen where Sunshine runs). |
| `--steam-library-install` | `off` | How a Steam install goes into a chosen library. `off`: `steam://install` only, Steam's dialog on the PC picks the library. `manifest` (see [Installing into a chosen library](#installing-into-a-chosen-library)): Sunlight writes a stub manifest in the library, then restarts the Steam client once no game runs; with several libraries an install without `{"library"}` asks which one through a [prompt](#prompts), and the Steam provider gets `install_library`. |
| `--steam-ack-timeout` | `25s` | Linux. After it sends a game to a running Steam client, the runner reads Steam's `logs/console_log.txt`. If the client logs neither `ExecuteSteamURL` nor a `GameAction` for the app within this time, and the game did not start, the launch fails with `error_code` `steam_not_responding` or `steam_logged_off`. Without this check, the launch would wait 3 minutes in silence. There is no check while the client started less than 90 s ago, or when the runner cannot read the log. `0` disables the check. |
| `--steam-restart-cmd` | | Shell command that restarts the Steam client for `--steam-library-install manifest`. Default: `steam -shutdown`, wait for the client to come back (steam-headless' supervisor restarts it), else start `steam -silent`. |
| `--steam-uninstall` | `auto` | How a Steam uninstall, and the cancel of a download, happens. `dialog`: `steam://uninstall`, Steam asks for a confirmation on the PC. `restart` (see [Uninstalling without Steam's dialog](#uninstalling-without-steams-dialog)): Sunlight removes the game's manifest and folders while it restarts the Steam client, once no game or stream runs; no dialog. `auto`: `restart` with `--steam-library-install manifest` and no `--steam-restart-cmd`, else `dialog`. |
| `--steam-launch-args` | | Arguments added to every Steam launch (`steam -applaunch <appid> <args>`). Placeholders `{width}`, `{height}`, `{fps}`, `{hdr}` (0/1), `{resolution}` (`WxH`), `{appid}` from the stream; a `-flag {value}` pair is dropped when the value is unknown. Game-specific, so rarely useful for every game. |
| `--steam-engine-resolution` | `all` | Start the Steam games made with these engines at the stream resolution, with the engine's own arguments after `--steam-launch-args` (see [Game resolution](#game-resolution)): `all`, `none`, or a list of `unity`, `unreal`, `source`, `godot`. The others keep the resolution they saved. |
| `--steam-unity-resolution` | `true` | `false` leaves Unity out of `--steam-engine-resolution`. |
| `--steam-gamescope` | `false` | Linux: run the Steam games launched during a stream inside gamescope at the stream resolution and frame rate (see [Gamescope](#gamescope)). Needs the Steam client started with `STEAM_GAME_LAUNCH_SHELL`. |
| `--steam-gamescope-cmd` | `gamescope -W {width} -H {height} -w {width} -h {height} -r {fps} -f` | The gamescope command of `--steam-gamescope`, with the placeholders of `--steam-launch-args`. |
| `--agent-socket` | `/run/sunlight/agent.sock` in Docker | Agent socket for `agent` / `auto`. |
| `--confirm-cmd`, `--confirm-delay` | none, 3s | Shell command run after an install/uninstall URI, to accept the client dialog (see below). Gets `SUNLIGHT_STEAM_URI`, `SUNLIGHT_ACTION`, `SUNLIGHT_APPID`. With the agent, set it on the agent side. |
| `--allow-cidr` | | Extra networks allowed besides the LAN, for example `100.64.0.0/10` for Tailscale. |
| `--allow-any` | `false` | Disable the network filter. |
| `--mdns` | `true` | Advertise `_moonshine._tcp`. |
| `--sunshine-state` | auto | `sunshine_state.json`: Sunshine's unique id (published) and the devices paired with Sunshine. Default: `file_state` from Sunshine's config directory. |
| `--sunshine-restart-cmd` | auto | Shell command that restarts Sunshine for `POST /v1/sunshine/restart` (see [Restarting Sunshine](#restarting-sunshine)). Default on Linux: `systemctl restart steam-headless-sunshine` when that unit exists, else `systemctl --user restart sunshine` when that one does; on Windows the `SunshineService` service, when the account running Sunlight may stop and start it. `none` disables restarts. |
| `--sunshine-config` | auto | Sunshine's `sunshine.conf` or config directory. Default: the first of `$XDG_CONFIG_HOME/sunshine`, `~/.config/sunshine`, the Flatpak one, the `.config/sunshine` next to the Steam root (steam-headless), `/home/default/.config/sunshine`; on Windows `%ProgramFiles%\Sunshine\config`. |
| `--sunshine-dir` | directory of `--sunshine-config` | Sunshine's config directory, where the relative paths of `sunshine.conf` point (`credentials/`, `sunshine_state.json`), when `--sunshine-config` is a file kept elsewhere. The NixOS module sets it: there `sunshine.conf` is in the Nix store and the rest in `~/.config/sunshine`. |
| `--tls-from-sunshine` | `auto` | Serve Sunshine's certificate (see [Sunshine pairing](#sunshine-pairing)): `auto` when readable, Sunlight's own otherwise; `on` fails at start if it cannot be read; `off` always serves Sunlight's own. |
| `--export-binary` | | Copy the executable to this path at startup. |
| `--control-socket` | `<data-dir>/control.sock` (`/run/sunlight/control.sock` in Docker) | Unix socket where `sunlight launch` and `sunlight stop` reach the server. |
| `--sunshine-app` | `Sunlight` | Name of the generic Sunshine app, returned by the launch endpoint. |
| `--hide-idle-cursor` | `3s` | During a game session, hide the X cursor once the pointer has not moved for this long, counted from the runner's start, and show it again when it moves (XFixes on the game's X display, from the runner). A pointer left still since before the launch is hidden 3 s after the start, or at once when the game is ready. KWin gives no pointer focus to a window that appears under a still pointer, so the hide would not reach the cursor it draws. At the start, at ready and when the window under the pointer changes, the runner therefore first nudges the pointer: a 1 px relative motion and its return, written to a writable evdev pointer (on steam-headless, Sunshine's virtual mouse; the runner's user must be in the `input` group). It sends no button and nothing else, at most once every 2 s. Then it hides again. It looks at the pointer's position, not at input events, so a stream client that sends motion events without moving the pointer does not keep it on screen. On KWin with rootless Xwayland it covers X windows: games and the Steam client. `0` disables it. |
| `--ready-timeout` | `2m` | How long ready detection looks for the game before giving up (`game.ready` with reason `timeout`: clients offer to show the stream, they do not reveal it by themselves), counted from the launch. A game's or provider's `ready.timeout_seconds` wins. See [Game ready](#game-ready). |
| `--steamgriddb-api-key` / `--steamgriddb-api-key-file` | | [SteamGridDB API key](https://www.steamgriddb.com/profile/preferences/api). Enables SteamGridDB artwork for every provider. Can also be set in the web UI (**Settings › Artwork and metadata**); a flag or environment value wins and cannot be changed there. |
| `--igdb-client-id`, `--igdb-client-secret` / `--igdb-client-secret-file` | | Twitch application credentials for IGDB metadata. Can also be set in the web UI. |
| `--artwork-prefer` | `steamgriddb` | When both exist, which artwork wins: `steamgriddb` or `provider` (Steam CDN). The other one fills the gaps. (`portrait_clean` only comes from SteamGridDB or a local file.) |
| `--language` | `en` | Default language of game descriptions, download hints and prompts, and the language of categories and tags. Clients pick another language with `?lang=` or `Accept-Language` (see [Languages](#languages)). |
| `--web` | `true` | Serve the web UI on the same address. |
| `--web-password` / `--web-password-file` | generated | Web UI password (at least 8 characters). Without it, a random one is generated on the first start and logged once; it is then kept hashed in `web.json`. |
| `--hide-console` | `false` | Windows: close the console window (the logon task uses it). |
| `--mcp` | `true` | Serve the MCP endpoint (`/mcp`, with tokens from the web UI) and the local `sunlight mcp` bridge. |
| `--mcp-listen` | `:47901` | Plain HTTP address of the MCP endpoint (`http://<pc>:47901/mcp`), for MCP clients that refuse the self-signed certificate. Empty disables it. |
| `--log-file` | `<data-dir>/sunlight.log` with `--hide-console` | Also write the logs to this file (mode 0600, rotated at 10 MB to `.old`). |

`sunlight mcp` takes `--data-dir` (local mode), or `--url`, `--token` and `--fingerprint` (remote mode). `sunlight agent` takes `--agent-socket`, `--steam-cmd`, `--confirm-cmd`, `--confirm-delay`. `sunlight launch` and `sunlight stop` take `--control-socket`.

Web service responses (Steam store details, 7 days; SteamGridDB artwork, 30 days, 7 days for "not found") are cached in `<data-dir>/cache`.

## Launching games through Sunshine

Moonshine streams with Sunshine, and Sunshine starts a stream by running an app's command. Sunlight games use `sunlight launch` as that command:

- `sunlight launch <provider> <id>` starts that game. It asks the server for the launch plan over the control socket, starts the game, **stays alive while the game runs** (Sunshine ends the stream when the game exits) and, when Sunshine terminates it (the user quits the app), stops the game.
- `sunlight launch` without arguments starts the game Moonshine queued with `POST /v1/games/{provider}/{id}/launch`. This way one generic Sunshine app named `Sunlight` (`--sunshine-app`) can start any game: Moonshine queues the game, then starts a stream of that app. The request expires after 2 minutes.
- `sunlight stop [<provider> <id>]` stops the game. Use it as the app's *undo* command: on Windows, Sunshine may kill the runner without letting it clean up. Nothing running is not an error.
- Sunshine exports `SUNSHINE_CLIENT_WIDTH`, `SUNSHINE_CLIENT_HEIGHT`, `SUNSHINE_CLIENT_FPS`, `SUNSHINE_CLIENT_HDR`, `SUNSHINE_APP_NAME` and others to the command. `sunlight launch` forwards all `SUNSHINE_*` variables to the provider, which can use them in the command line (see `--steam-launch-args`). Process-based games (emulators) also inherit them in their environment.

When the `Sunlight` app is missing from Sunshine (or runs another command), launches cannot work: the web UI says so on every page, and its **Add** button writes the entry to Sunshine's `apps.json` (with a backup; restart Sunshine afterwards). The launch endpoint also returns `"sunshine_app_status"` then. To do it by hand, add the apps in Sunshine's web UI or in `apps.json` (example: [`deploy/sunshine/apps.json.example`](deploy/sunshine/apps.json.example); keep your existing entries):

```json
{
  "name": "Sunlight",
  "cmd": "/run/sunlight/sunlight launch",
  "prep-cmd": [{ "do": "", "undo": "/run/sunlight/sunlight stop" }],
  "auto-detach": "false",
  "exit-timeout": "15"
}
```

`/run/sunlight/sunlight` is the binary the sidecar exports into the volume shared with steam-headless, and `/run/sunlight/control.sock` the control socket it creates there (the CLI finds it on its own). On Windows, use the path of `sunlight.exe`; the socket is `%AppData%\sunlight\control.sock`, so run Sunshine's commands as the same user as the server. `auto-detach: false` keeps Sunshine from treating a quick exit as a detached launcher. `exit-timeout` gives the runner time to stop the game (it waits 10 s after the polite request before killing).

How a Steam game is followed: `steam steam://rungameid/<appid>` returns at once, so the runner waits (up to 3 minutes) for the game processes. On Linux these are Steam's `reaper SteamLaunch AppId=<appid>` and its descendants, plus any process with `SteamAppId=<appid>` in its environment; on Windows, the registry value `HKCU\Software\Valve\Steam\Apps\<appid>\Running` and the processes whose executable is in the install folder. If the game is already running, the runner attaches to it. Stopping sends SIGTERM (Windows: `taskkill`, which closes the windows), then kills after 10 s. Whether a game starts fullscreen is the game's own setting; Steam has no generic switch.

### Game resolution

Many games keep the resolution of their last run in their settings, whatever the size of the desktop. Hollow Knight: Silksong (Unity), for example, opens a window as large as the desktop but renders in 2560x1080 when the client streams 2560x1440. Some engines have launch arguments that override the saved resolution. With `--steam-engine-resolution` (`all` by default), Sunlight recognizes the engine of a Steam game from its files and starts it with these arguments:

```sh
steam -applaunch <appid> [--steam-launch-args] <engine arguments>
```

| Engine | Arguments | Detection, in the install folder |
|---|---|---|
| `unity` | `-screen-width W -screen-height H` | `UnityPlayer.so` (native Linux) or `UnityPlayer.dll` (Windows, also through Proton), or a `<game>_Data` folder holding Unity's `globalgamemanagers`, `mainData` or `data.unity3d` (older players linked into the executable). At the root or one folder down. |
| `unreal` | `-ResX=W -ResY=H` | Unreal Engine 4 and 5: `Engine/Binaries`, `<project>/Content/Paks/*.pak` or `<project>/Binaries/<platform>/*-Shipping*`. Unreal Engine 3: a `Binaries` folder next to a `<game>/CookedPC*` folder. At the root or one folder down. |
| `source` | `-w W -h H` | Source: `<mod>/gameinfo.txt` (`tf/gameinfo.txt`). Source 2: `game/<mod>/gameinfo.gi` (`game/dota/gameinfo.gi`). |
| `godot` | `--resolution WxH` | Godot 3 and 4: a `.pck` file starting with Godot's `GDPC` signature (the `.pck` sound banks of Wwise do not count), or an executable that ends with an embedded pack. At the root or one folder down. |

- **Resolution:** `SUNSHINE_CLIENT_WIDTH` and `SUNSHINE_CLIENT_HEIGHT`, which Sunshine passes to the app's command (`sunlight launch`). When the display follows the client (steam-headless' `sunshine-set-display`), it is also the size of the desktop the game starts on. Without these variables (a launch outside a Sunshine stream), nothing is added.
- The game gets its arguments through `steam -applaunch`, after the user's own launch options in Steam. Most games save the resolution they ran at, so a later launch without Sunlight starts at the last stream resolution.
- Full screen stays the game's own setting: Sunlight passes no full screen argument (Unity's `-screen-fullscreen` made Hollow Knight: Silksong forget its saved language).
- When `--steam-launch-args` already sets the size with the engine's arguments (`-screen-width`/`-screen-height`, `ResX=`/`ResY=`, `-w`/`-h`/`-width`/`-height`, `--resolution`), Sunlight adds nothing. Games of other engines (CryEngine, id Tech, in-house engines...) are launched as before (`steam://rungameid/<appid>` without launch arguments).
- Sunlight logs `launching at the stream resolution` with the engine it found.
- `--steam-engine-resolution=none` (`SUNLIGHT_STEAM_ENGINE_RESOLUTION=none`, `settings.steam-engine-resolution = "none"` in the Nix modules) turns it off; `unity,source` limits it to these engines. `--steam-unity-resolution=false` (`settings.steam-unity-resolution = false`) leaves Unity out.

### Gamescope

For every engine, `--steam-gamescope` (Linux, off by default) runs the Steam games that Sunlight launches during a stream inside [gamescope](https://github.com/ValveSoftware/gamescope), nested in the desktop: a full screen gamescope window at the stream resolution and frame rate, in which the game sees a screen of exactly that size. A game that opens a smaller window, or keeps another resolution, is scaled to the stream.

```sh
gamescope -W <W> -H <H> -w <W> -h <H> -r <FPS> -f -- <the game's launch command>
```

- **How:** Steam starts games itself, and has no setting to wrap all of them. The Linux client runs each game's launch command with `/bin/sh -c "<command>"`, or, when it was started with the environment variable `STEAM_GAME_LAUNCH_SHELL`, with `$STEAM_GAME_LAUNCH_SHELL "<command>"` (a variable of the client, not documented by Valve: seen in client 1797451042, December 2026). Point it to a script running `sunlight steam-launch-shell "$@"`: for each launch it asks the server (control socket) whether the game is one Sunlight is launching with gamescope, and runs the command in gamescope if so; any other launch, or a server that does not answer within 3 s, runs as with `/bin/sh -c`.
- The client reads the variable when it starts: restart it after setting it. Sunlight logs a warning at launch when the running client does not have it (the game then runs without gamescope).
- In the Nix edition of steam-headless, `steamHeadless.sunlight.gamescope.enable = true` does all of it: gamescope in the image, `STEAM_GAME_LAUNCH_SHELL` in the container environment, `--steam-gamescope`. The launch shell runs in the Steam client's own namespace, where the container's `XDG_RUNTIME_DIR` does not exist: it then gives gamescope a private one.
- `--steam-gamescope-cmd` changes the command (`gamescope -W {width} -H {height} -w {width} -h {height} -r {fps} -f` by default, same placeholders as `--steam-launch-args`).
- Without the stream resolution (a launch outside Sunshine), the game runs without gamescope. The engine arguments above still apply inside gamescope.

### Game ready

`game.started` comes when the game's processes are found, long before the game shows: the stream still has the desktop, Steam's "launching" dialog, a launcher or a splash screen. So the runner (`sunlight launch`, next to the display) runs **ready probes** and reports when the game is on screen. The server marks the session `ready` and sends `game.ready`; Moonshine keeps its loading screen over the stream until then. Readiness is always detected, never a fixed delay: the deadline only says that detection gave up.

**Probes.** Each provider has a default (a custom provider definition or one of its entries can set `ready`), and any game, Steam included, can have its own in the web UI (**Ready detection** on the game page), with `PUT /v1/manage/games/{provider}/{id}/ready`, or with the MCP tool `set_ready`. Without any setting, the probe is `fullscreen`.

```json
"ready": {
  "match": "any",
  "timeout_seconds": 180,
  "debounce_ms": 750,
  "probes": [
    {"type": "fullscreen"},
    {"type": "image", "image": "emu-oot-1a2b3c4d.png", "region": {"x": 0.3, "y": 0.1, "w": 0.4, "h": 0.2}, "threshold": 0.9},
    {"type": "log", "path": "~/.local/share/emulator/log.txt", "pattern": "Boot finished"},
    {"type": "command", "command": "curl -sf http://localhost:8080/ready", "interval_ms": 2000}
  ]
}
```

- `fullscreen`: a window of the game covers the display. `window`: a window of the game is shown (at least 160×120), full screen or not. Both take an optional `title` (regular expression) and `owner`: `game` (default: the windows of the game's processes) or `any` (any process; `title` required: Big Picture, a game started through a launcher that already runs).
- `image`: the `region` of the screen (fractions of the display, so any stream resolution works; the whole screen without it) looks like the reference `image` (a file saved by the web UI in `<data-dir>/ready`, or an absolute path), with a similarity of at least `threshold` (0.9). Compared in grayscale at low resolution (at most 64×64, zero-mean normalized correlation), about 2.5 times a second.
- `log`: a line matching `pattern` is written to `path` after the launch (the file is read from its size at the launch; a file truncated, created later or replaced, such as a log the game rotates when it starts, is read from its start). For a game drawing in a native Wayland window, which window probes cannot see, this is the way: Longshot (Ocarina of Time) is ready with `{"type": "log", "path": "~/Games/Longshot/logs/longshot_log.txt", "pattern": "vk: present: |vi: \\d+ frames presented"}`.
- `command`: the command exits with 0. Run every `interval_ms` (1 s by default; never two at once), with `SUNLIGHT_PROVIDER`, `SUNLIGHT_GAME_ID` and `SUNLIGHT_PIDS` in its environment; `shell` as for game commands.
- `match`: `any` (default: the first probe that holds) or `all` (every probe at the same time). `debounce_ms` (750): window and image probes must hold this long, so a splash screen that flashes by does not count; log and command probes count at once. `immediate: true` (no probe) is for things on screen from the start: the desktop shortcut. `steam-bigpicture` waits for the full screen window titled `Steam Big Picture Mode` of any process.
- Every probe takes `interval_ms`, and `delay_ms` (0 to 60000, default 0): the probe counts as matched only this long after it matched. Use it for a sign that comes a little before the picture, such as a log line written before the game's own fade-in (Ocarina of Time through Longshot: about 7 s). A level probe (window, image) must also still match after the delay. At most 8 probes.

**Reasons.** `fullscreen`, `window`, `image`, `log`, `command`: the probe that made the game ready (with `all`, the last one to hold). `immediate`: nothing to wait for. `timeout`: **detection gave up** after `timeout_seconds` (else `--ready-timeout`, 2 minutes); the game may well be on screen, but nothing proved it, so a client should not drop its loading screen by itself: it offers a **Show anyway** button. There is never a `game.ready` before the game runs. If the deadline passes while the session is still `starting` (Steam is still launching the game, or waits for an answer on the PC), there is no `game.ready`. If the game starts later, detection goes on for 30 s more, then ends as `timeout`. If the game never starts, the session fails with no `game.ready`.

**Detection details.** The session and the event carry `detection`: `{"match", "elapsed_ms", "error", "probes": [{"type", "matched", "checks", "state", "score", "best_score", "threshold", "error"}]}`. `state` is the last state of the windows (`none`, `shown`, `fullscreen`), `score` and `best_score` the last and best image similarity, `error` the last problem (no display, file missing, command not found), so a `timeout` explains itself.

**Setting up an image probe** (web UI, **Ready detection**): start the game and wait for a screen that only shows once it is ready (its title menu); **Grab the PC's screen** (or **Upload a screenshot**: PNG or JPEG, from any machine), drag a rectangle over a distinctive part (a logo, a menu title), **Use this part as the reference**, then **Test now**, which shows the current score of each probe (image probes against the current screen, log probes against the whole file, commands run once), and **Save**. Grabbing needs the server to see the display (`409 no_display` in a sidecar: upload a screenshot instead).

- **Which windows:** the top-level windows owned by the game's processes, the ones the runner already follows: the command's process tree for emulators and games added by hand (descendants and process group), the `reaper SteamLaunch` tree and the `SteamAppId` processes for Steam on Linux, the processes in the install folder on Windows.
- **Linux:** the runner reads the X display it inherits from Sunshine (`DISPLAY`: `:0` for the Xwayland of the KDE steam-headless, `:55` for the Xorg one; without `DISPLAY`, the first socket in `/tmp/.X11-unix`), with Sunlight's own X11 client: no `xprop`, `xdotool` or libX11 needed in the image. A window is full screen when its `_NET_WM_STATE` has `_NET_WM_STATE_FULLSCREEN`, or when it covers the root window (borderless). Windows come from the window manager's `_NET_CLIENT_LIST`, or from the root's children without one; the owner is `_NET_WM_PID` (set by SDL, GTK, Qt, Wine and Proton). Screen captures use X11 `GetImage` on the root window; a rootless Xwayland (the KDE steam-headless) refuses it, and the visible X windows are read instead, the topmost full screen one first (InputOnly windows, such as the one KWin keeps over the screen, never count). There, the desktop itself is a Wayland surface: nothing can be captured until a game (or Steam) shows an X window, so grab the screen once the game is up. On KDE's Wayland session, the X11 stack runs ahead of the screen: Xwayland maps, raises and focuses a game's window before KWin has its first frame, and the stream still shows the desktop meanwhile (840 ms for Silksong on Mewenn, longer than the debounce on some launches). So the runner also follows KWin's own stack. It loads a small KWin script over the session bus (`org.kde.KWin /Scripting`; `DBUS_SESSION_BUS_ADDRESS`, else `$XDG_RUNTIME_DIR/bus` or `/run/user/<uid>/bus`). The script sends each change back (windows, focus, geometry, opacity, full screen, first frame), and the runner unloads it when the session ends. The window probes then also need KWin to paint the game's window, opaque, covering the screen, active, with no other painted window above it (a panel or a popup counts). A window that goes away and comes back between two looks starts the debounce again. A game with no X window (native Wayland) is judged on KWin's stack alone. Without KWin, the X11 checks are used alone. The session's `detection.compositor` says which (`kwin`, or `x11` with the reason), and `sunlight windows -watch 1m` prints both stacks, KWin's on `kwin` lines.
- **Windows:** the visible, not minimized top-level windows of the game's processes; full screen when one is the foreground window and covers its monitor (exclusive or borderless full screen). Captures use GDI (`BitBlt` of the screen), which can be black for exclusive full screen games.
- **Never blocks a launch:** detection never fails nor delays a launch. Without a display, window and image probes report the error in `detection` and the other probes go on; with nothing else to look at, the session ends as `timeout`. A game drawing in a native Wayland window (not through Xwayland) is not seen on Linux. The checks stop once the session is ready or over. If the runner never reports (an older `sunlight launch`), the server marks the session ready (`timeout`, with a `detection.error`) 5 s after the deadline.
- `GET /v1/sessions` shows `ready`, `ready_at`, `ready_reason` and `detection`, so a client that connects late or misses the event can poll. Sessions keep them in `game.stopped`.

If the runner dies without reporting (killed), the session stays as `orphaned`: `sunlight stop` run where the game runs stops it, and the API can stop it when the server itself runs next to the game (Windows).

### Shortcuts

The built-in `system` provider lists two shortcuts, launched and stopped like games (`POST /v1/games/system/{id}/launch`, then a stream of the `Sunlight` app; `.../stop`):

| id | Name | What `sunlight launch` does |
| --- | --- | --- |
| `desktop` | `Bureau` / `Desktop` (French or not, from `--language`) | Starts nothing: the stream shows the desktop. The runner waits until Sunshine ends the stream or a stop is requested. Always listed. |
| `steam-bigpicture` | `Steam Big Picture` | Runs `steam steam://open/bigpicture` (`steam.exe` on Windows; the command of launch plans, detached so a `steam` that becomes the client is never killed) and waits the same way. At the end it runs `steam steam://close/bigpicture`: Big Picture closes, Steam keeps running. Listed only with the Steam provider: Steam installation found and `--steam` not `false`. |

Shortcuts are games with `"kind": "shortcut"` (games have `"kind": "game"`; clients treat a missing kind as a game). `/v1/games` leaves them out unless `kind=shortcut` or `kind=all` is given, and `GET /v1/shortcuts` lists them. Their sessions, events (`game.starting`, `game.started`, `game.stopped`) and `/v1/activity` entries work as for games, but they stay out of the play statistics: no `last_played`, `playtime_minutes` or `activity` on the shortcut, so `sort=recent` and `sort=playtime` are not affected. They get no SteamGridDB artwork or IGDB metadata (a search for "Desktop" would only find unrelated games). An orphaned Big Picture session stopped by the server is closed by opening `steam://close/bigpicture` through the server's Steam launcher (`--launcher`: exec or agent); the agent allows `steam://open/bigpicture` and `steam://close/bigpicture` next to install and uninstall.

## Providers

A provider implements `provider.Provider` (`internal/provider`): an id used in URLs, a display name, `Games` and `Game`. Optional capabilities are interfaces:

| Interface | Capability | Steam |
| --- | --- | --- |
| `Launcher` (`LaunchPlan`) | launch and stop | `steam steam://rungameid/<appid>`, followed through Steam's processes |
| `Installer` | install, uninstall, downloads, libraries | `steam://install` / `steam://uninstall`, appmanifest tracking |
| `MetadataSource` (`Details`) | description, genres, media... | Steam store `appdetails` |
| `Runner` | background job | download tracker |

The built-in `system` provider (see [Shortcuts](#shortcuts)) only implements `Launcher`: its capabilities are `launch` and `stop`, and `system` cannot be used as a custom provider id.

Every game carries `categories` and `tags` (see below), so clients and the web UI can filter any provider the same way.

Providers do not run games themselves: `LaunchPlan` returns a command, extra environment, and how to follow the game (`process`: the command is the game, as for an emulator; `steam`: the game is handed to Steam; `hold`: nothing to follow, the session lasts until the stream ends or a stop, then an optional stop command runs, used by shortcuts). The plan runs wherever Sunshine runs `sunlight launch`, which is not the server's container in the sidecar setup. A game can carry a `steam_appid` (exact SteamGridDB match) and a `platform` (for emulators). Artwork from SteamGridDB is added by the registry for every provider, so a new provider gets it for free.

### Categories and tags

- **Categories** say what a game is. For Steam: the store genres (Action, RPG, Indie...).
- **Tags** say what it offers, or how you sorted it. For Steam: the store features (Single-player, Full controller support, Remote Play...) and the user's **Steam collections**, with `Favorites` and `Hidden` for the two built-in ones. Collections come from `userdata/<id>/config/cloudstorage/cloud-storage-namespace-1.json` (current client), or from the `tags` of `sharedconfig.vdf` (older clients). Dynamic collections (saved filters) are skipped. The file is read again when it changes.

The store data arrives in the background: at startup, and when games appear, Sunlight fetches the store details of games it does not know yet, one every 1.5 s, installed games first (it pauses 5 minutes when the store rate-limits). Each game that gains categories or tags sends a `metadata.updated` event. Labels are in the `--language` language and are cached with the descriptions (7 days).

`GET /v1/games?category=RPG&tag=Favorites` filters (every value must match, case-insensitive, repeatable), and `GET /v1/categories` returns the counts for the games that match the same filters.

## Manual games and custom providers

Besides the built-in Steam provider, providers can be **declared** in JSON files, `<data-dir>/providers/<id>.json`. The web UI (**Providers**: a settings form for each provider, with a JSON tab for the rest; **+ Add game** in the library), the API and the MCP tools write them; editing the files by hand works too (restart, or save from the UI, to reload them). A file that cannot be used is kept and reported with its error.

**Manual games** live in the `custom` provider ("Custom games"): a name and the command that starts the game. **Providers › Custom games** (or **Providers › Add a game by hand**) lists them with Add, Edit and Remove; from a game page, **Edit** changes it and **Remove** deletes it.

**Settings forms.** Each definition comes with a `form` that the web UI renders: sections of typed fields (`text`, `textarea`, `path`, `command`, `bool`, `list`, `select`, `env`) bound to the keys of the definition, a `scan` section that edits the folders one by one and a `games` section for the entries added by hand. A type adapts the form of its definitions through its `Form` hook (Lichii explains which settings it finds by itself), so a new type gets a settings page without web UI code. Empty fields show the type defaults in grey, taken from `effective`.

```json
{
  "id": "custom", "name": "Custom games",
  "games": [
    {"name": "Celeste", "command": "/opt/celeste/Celeste", "shell": false,
     "categories": ["Platformer"], "tags": ["Indie"],
     "artwork": {"portrait": "/home/me/covers/celeste.png"}}
  ]
}
```

**A provider for an emulator** scans folders and starts each file with a command template:

```json
{
  "id": "pcsx2", "name": "PlayStation 2",
  "executable": "/usr/bin/pcsx2-qt",
  "command": "{exe} -fullscreen -batch -- {path}",
  "platform": "ps2",
  "scan": [{"path": "/mnt/roms/ps2", "label": "PS2", "extensions": [".iso", ".chd"], "clean_names": true}],
  "hidden": ["some-demo"]
}
```

- **Command placeholders:** `{exe}` (the `executable`), `{path}` (the game file), `{file}`, `{stem}`, `{dir}`, `{name}`, `{id}`, `{platform}`, and the stream values `{width}`, `{height}`, `{fps}`, `{hdr}` (0/1), `{resolution}`, `{app_name}`. Without a shell, the command is split into arguments (quotes respected) and never goes through a shell; an argument whose placeholder is unknown is dropped with the `-flag` before it. With `"shell": true` it runs with `sh -c` (`cmd /C` on Windows), values shell-quoted.
- **Fields:** `id`, `name`, `type`, `description`, `disabled`, `executable`, `command`, `shell`, `working_dir`, `env`, `platform`, `categories`, `tags`, `scan`, `games`, `hidden`, `steam_shortcut_art`, `ready` (see [Game ready](#game-ready)). A scan root has `path` (absolute), `label` (added as a category), `platform`, `categories`, `tags`, `extensions`, `recursive` (default true), `exclude` (regular expression), `skip_updates` (Switch updates and DLC), `clean_names` (drop `(USA)`, `[v0]`...). An entry in `games` has `id`, `name`, `path`, `command`, `shell`, `working_dir`, `env`, `platform`, `categories`, `tags`, `description`, `developers`, `publishers`, `release_date`, `steam_appid`, `igdb_id`, `steamgriddb_id`, `artwork`, `ready` (wins over the definition's); **an entry with the id of a scanned game overrides it** (that is what **Edit** on a scanned game writes), and **Hide** adds the id to `hidden`.
- **Artwork:** `portrait`, `portrait_clean` (the cover without the logo), `hero`, `logo`, `header`, `icon`: URLs, or absolute paths of local images, served by the API at `/v1/games/{provider}/{id}/artwork/{kind}` (image files only). With `steam_shortcut_art` (default for typed providers), the artwork that Steam ROM Manager gave to a Steam shortcut pointing at the same file is used (never as `portrait_clean`: those grids have the logo). SteamGridDB fills the rest by name (or `steam_appid`, or the exact `steamgriddb_id`). Local artwork always wins over SteamGridDB.
- **Launch and stop:** the game is the command's process. It runs in its own process group, so **Stop** (or the end of the stream) stops the emulator and its children.
- **Preview** (`POST /v1/manage/providers/preview`, the **Preview** button, the `preview_provider` tool) runs a definition without saving it: the games found, warnings (missing executable, unreadable folder) and the commands of the first games.

### Artwork and metadata

Set the keys in **Settings › Artwork and metadata** (or with flags). They are checked against the service before they are saved, apply at once (no restart), and stay on the PC.

- **SteamGridDB** gives covers, backgrounds, logos and icons to every game, by Steam app id or by name. Key: log in on steamgriddb.com, Preferences › API.
- **Covers without logo.** `artwork.portrait_clean` is a 600×900 cover with no title on it, for screens that draw the game's name or logo themselves. It comes only from SteamGridDB (grids of the `no_logo` style): Steam CDN, IGDB and Steam ROM Manager covers have the logo, so they never fill it. It stays empty when SteamGridDB has none; clients then fall back to the background (`hero`). A custom game can set it as a local file or URL, and the **Artwork** page lets you pick any cover or URL for it.
- **Choosing per game.** The **Artwork** button of a game page (any provider, Steam included) shows what SteamGridDB, IGDB and the provider offer for each kind (cover, cover without logo, background, logo, banner, icon), grouped by source, with a filter to show one source only (remembered for the browser session). Pick an image or keep the automatic one, or paste an https URL. When a source found the wrong game, search it there (or type its id) to take the images and details of the right one. **Refresh from sources** asks them again, ignoring the cache. Choices live in `overrides.json` and apply to every client.
- **IGDB** gives the details of games of any platform. Credentials: in the [Twitch developer console](https://dev.twitch.tv/console/apps/create), register an application (any name, OAuth redirect `http://localhost`, category Application Integration, client type Confidential), copy the Client ID and generate a secret.
- **Steam store**, without a key, for games whose name is exactly a Steam game's (or whose entry has `steam_appid`): description in the client's language, developers, publishers, release date, Metacritic, screenshots, trailers.

Games of custom providers (and of any provider without its own metadata) are completed in the background, like artwork, cached 30 days (7 days for "not found"), and a `metadata.updated` event is sent when a game gains something. Sources are merged field by field: values typed in the entry first, then the Steam store, then IGDB. Genres become **categories** and game modes (Solo, Multijoueur, Coopération...) **tags**, translated to the `--language` language so they merge with the Steam labels; the source artwork (IGDB cover, Steam CDN) is used only where SteamGridDB has nothing. Names are matched strictly (same words, ignoring case, accents and punctuation; a missing word is tolerated only for long titles, never a number): when a game is not found or the wrong one is, set `igdb_id` (shown on its igdb.com page) or `steam_appid` in the game form. Games of the Steam provider keep the store details only.

### Lichii

`"type": "lichii"` is a provider type for Lichii (an Eden fork for Nintendo Switch and Switch 2). When `~/Applications/Lichii*.AppImage` (or `lichii` in `~/.local/bin` or `PATH`) exists and no Lichii provider is saved, a `lichii` provider is detected and listed with its defaults:

- executable: the newest AppImage; command: `{exe} -f -g {path}` (fullscreen);
- folders: the game directories of `~/.config/lichii/qt-config.ini`, labelled `Switch` or `Switch 2` (a path containing `switch2`);
- extensions `.nsp .xci .nsz .xcz .nup .nx`, updates and DLC skipped, names cleaned, Steam ROM Manager artwork;
- play time from `~/.local/share/lichii/play_time/playtime.bin`, by the title id in the file name (`[0100...]`);
- status (System page): version from the logs, keys present, folders and warnings.

Saving the definition keeps only what you set; every field you leave out keeps its default. For example, to add a game outside the folders and list only two folders:

```json
{"id": "lichii", "name": "Lichii", "type": "lichii",
 "scan": [{"path": "/mnt/roms/switch", "label": "Switch"}, {"path": "/mnt/roms/switch2", "label": "Switch 2"}],
 "games": [{"name": "Zelda: Ocarina of Time", "command": "/home/me/.local/bin/longshot-launch"}]}
```

## AI assistants (MCP)

Sunlight is an [MCP](https://modelcontextprotocol.io/) server. An assistant can check the status, list, start and stop games, install them, add games by hand, write, preview and save custom providers, browse folders for ROMs, and read the logs. Tools: `get_status`, `list_games`, `get_game`, `launch_game`, `stop_game`, `list_sessions`, `install_game`, `uninstall_game`, `cancel_install`, `list_providers`, `get_provider`, `provider_format` (the full definition reference, with examples), `preview_provider`, `save_provider`, `delete_provider`, `save_game`, `delete_game`, `list_files`, `read_logs`, `get_settings`, `set_service_keys` (SteamGridDB and IGDB keys the user gives), `list_prompts` and `answer_prompt` (answer or cancel a [prompt](#prompts)), `restart_sunshine` (`get_status` shows Sunshine's state under `sunshine`).

- **On the PC, or over SSH** (no token: it uses the local admin API through `admin.json`):
  ```sh
  claude mcp add sunlight -- sunlight mcp
  claude mcp add sunlight -- ssh user@pc sunlight mcp
  ```
- **Over HTTP, from any machine of the LAN** (Streamable HTTP, the way most MCP clients connect): create a token in **Settings › AI assistants** (shown once, with ready-to-paste commands), then:
  ```sh
  claude mcp add --transport http sunlight http://pc:47901/mcp --header "Authorization: Bearer slmcp_..."
  ```
  Other clients: `{"mcpServers": {"sunlight": {"type": "http", "url": "http://pc:47901/mcp", "headers": {"Authorization": "Bearer slmcp_..."}}}}`. The endpoint is a separate plain HTTP listener (`--mcp-listen`, default `:47901`) because MCP clients refuse the self-signed certificate of the main port. It accepts only MCP tokens, applies the LAN filter, and refuses browser requests from another origin; the token is not encrypted on the network, so keep it to a trusted LAN (or set `--mcp-listen ""` and use an encrypted option below).
- **Encrypted, from another machine:** the binary as a bridge that checks the certificate fingerprint:
  ```sh
  claude mcp add sunlight -- sunlight mcp --url https://pc:47900 --token slmcp_... --fingerprint <sha256>
  ```
  or `POST https://pc:47900/mcp` with the bearer token for clients that accept the self-signed certificate. The admin listener serves the same at `POST /v1/admin/mcp`.

Security: an MCP token gives full control of Sunlight, like the web password, and a provider runs its commands on the PC as the Steam user. Only give tokens to assistants you trust, and revoke them from Settings. Tokens are stored as SHA-256 hashes; `/mcp` accepts only MCP tokens (or, on the HTTPS port, a web session), never device tokens, and is behind the same LAN filter on both ports.

## Pairing

A device paired with Sunshine needs nothing more: see [Sunshine pairing](#sunshine-pairing). Other devices pair with a PIN:

1. Moonshine generates a 4-8 digit PIN, shows it and calls `POST /v1/pair` with `{"name": "...", "pin": "..."}`. It gets a `pair_id` and the certificate fingerprint.
2. Sunlight logs the request. On the PC (or `docker compose exec sunlight ...`), the owner runs `sunlight pair approve <PIN>` (`sunlight pair list` shows pending requests).
3. Moonshine polls `GET /v1/pair/{pair_id}` and receives the token once: `{"status": "approved", "token": "...", "fingerprint": "..."}`. It pins the certificate fingerprint and keeps the token in the Keychain.
4. Every other call sends `Authorization: Bearer <token>`. `sunlight clients list` and `sunlight clients revoke <id>` manage devices. A device that forgets the PC calls `DELETE /v1/pair` with its token, which revokes that token only.

While Moonshine polls, a `404` tells why the request is gone, by its error code: `pair_denied` (the owner rejected it: show "refused on the PC"), `pair_expired` (start again with a new PIN) or `pair_not_found`. Revoking a device (`sunlight clients revoke`, the web UI, or `DELETE /v1/pair`) also closes the `/v1/events` streams opened with its token, so the app reconnects and gets a `401` at once.

If the user closes the pairing screen, Moonshine calls `DELETE /v1/pair/{pair_id}` so the PIN does not linger on the PC. Pending requests expire after 5 minutes and at most 5 can be pending. If two requests use the same PIN, approval asks for the request id. Only token hashes are stored. The admin commands use a separate HTTP listener bound to `127.0.0.1` on a random port, with a random admin token, both written to `<data-dir>/admin.json` (mode 0600). The LAN port never serves the admin API.

### Sunshine pairing

A device already paired with Sunshine in Moonlight (or Moonshine) can use Sunlight without a PIN:

- **Sunlight serves Sunshine's own certificate** on its HTTPS port. It is Sunshine's `cert` / `pkey` from `sunshine.conf`, by default `credentials/cacert.pem` and `credentials/cakey.pem` in Sunshine's config directory. `/v1/info` `fingerprint` and the mDNS `fp` are then the SHA-256 of that certificate, the one Moonlight pinned when it paired, and `/v1/info` says `"tls_source": "sunshine"`. Sunlight reloads the files when they change (Sunshine regenerates them on a reset).
- **The client presents its Moonlight client certificate.** The HTTPS server asks for a client certificate but does not require one, so the web UI, PIN pairing and tokens keep working. If the certificate is one of the clients paired in `sunshine_state.json` (`root.named_devices[].cert`, or the older `root.devices[].certs[]`), the request is authenticated as that device, `sunshine:<uuid>`, with Sunshine's device name, and needs no token. Devices disabled in Sunshine (`"enabled": "false"`) are refused. A certificate that is not in the list is ignored: the request falls back to the bearer token, or `401`.
- **Sunshine stays the authority.** `sunshine_state.json` is read again when it changes (checked on every request and every 2 s). A device unpaired in Sunshine is refused at once and its open `/v1/events` streams are closed, as for a revoke. It cannot unpair itself through Sunlight: `DELETE /v1/pair` answers `409 sunshine_paired`.
- These devices have the rights of a paired device token, not those of the web UI (`/v1/manage`). `GET /v1/me` tells a client how it is authenticated. `sunlight clients list` shows them as "Sunshine pairing" (read-only; revoking them answers `409 sunshine_paired`). The web UI does not list them yet.
- `/v1/info` lists the feature `sunshine_pairing` while Sunshine's certificate is served and `sunshine_state.json` is readable. The startup log has a `sunshine pairing` line with the files used, `tls_source` and the number of paired devices.

Sunlight only reads Sunshine's files, and must run as a user who can read them: the Sunshine user on Linux (Sunshine keeps `cakey.pem` and `sunshine_state.json` private to it). On Windows, Sunshine's files are in `C:\Program Files\Sunshine\config`, often readable only by administrators. Sunlight then serves its own certificate (`auto`), and PIN pairing is used.

Switching to Sunshine's certificate changes Sunlight's fingerprint, so devices paired with a PIN before must pair again (or use Sunshine pairing). Browsers may offer to pick a client certificate when you open the web UI (for example Safari, on a Mac whose keychain holds Moonlight's): cancel the prompt, the web UI does not need one.

## API

Base URL `https://<pc>:47900`, JSON everywhere. Errors look like `{"error": {"code": "not_found", "message": "..."}}`.

| Method & path | Auth | Description |
| --- | --- | --- |
| `GET /v1/info` | none | Name, server id, version, API version, `features` (see below), provider ids, certificate fingerprint, `tls_source` (`sunshine` or `sunlight`: whose certificate is served), Sunshine id, `paired` (true if the request is authenticated as a device: valid token or Sunshine-paired client certificate). |
| `GET /v1/me` | device | How the client is authenticated: `{"device": {"id", "name"}, "auth": "sunshine" \| "token"}` (`"web"` for a web UI session). |
| `POST /v1/pair` | none | Start pairing (`202`). |
| `GET /v1/pair/{id}` | none | `pending`, or `approved` with the token (once). A request that is gone answers `404` with error code `pair_denied` (rejected with `sunlight pair deny` or in the web UI), `pair_expired` (not approved within 5 minutes, or its token not fetched in time) or `pair_not_found` (unknown id). Denied and expired ids are remembered for an hour, then become `pair_not_found`. |
| `DELETE /v1/pair/{id}` | none | The client withdraws its own pending request (knowing the request id is the authorization, as for `GET`): `204`, and the PIN leaves the pending list (`sunlight pair list`, web UI). `404 pair_not_found` when the request is unknown or already settled (approved, denied, expired). |
| `DELETE /v1/pair` | token | The device unpairs itself: revokes the bearer token it sends (`204`), and only that one. A web session cannot use it; revoking other devices stays an owner action. A device authenticated by Sunshine pairing gets `409 sunshine_paired`: unpair it in Sunshine. |
| `GET /v1/providers` | token | `{"providers": [{"id", "name", "capabilities": {"launch", "stop", "install", "metadata", "artwork", "edit", "cancel", "pause", "update", "install_library"}}]}`. `edit`: games can be added and changed through `/v1/manage/providers`. `cancel`, `pause` (pause and resume), `update` and `install_library` (install `{"library"}`) say which download actions the provider supports, so clients can grey out the others. |
| `GET /v1/games` | token | `{"games": [...], "total": n}` from every provider, sorted by name. Query: `provider=steam`, `installed=true\|false`, `category=...` and `tag=...` (repeatable, all must match), `q=` (name contains), `played=true\|false` (has `last_played` or play time), `state=...` (repeatable, any of them, e.g. `state=update_required`), `favorite=true\|false`, `hidden=true\|false` (hidden games are listed unless `hidden=false`), `kind=game\|shortcut\|all` (default `game`: [shortcuts](#shortcuts) are left out), `sort=name\|recent\|playtime\|size\|updated` (`recent`: last played first, never played last; `updated`: last installed or updated first), `limit=n` (after sorting; `total` counts the games before it), `refresh=true` (re-query owned games, rescan). Artwork not yet fetched from SteamGridDB is queued (`artwork.updated` event). |
| `GET /v1/shortcuts` | token | `{"shortcuts": [...]}`: the [shortcuts](#shortcuts) (`desktop`, `steam-bigpicture`), games with `"kind": "shortcut"`, sorted by name. |
| `GET /v1/categories` | token | `{"categories": [{"name", "count"}], "tags": [...]}` for the games matching the same query as `/v1/games`, most used first. |
| `GET /v1/games/{provider}/{id}` | token | One game with `details` (metadata) and resolved artwork. Query: `lang=fr` (else `Accept-Language`, else `--language`), `details=false`. |
| `POST /v1/games/{provider}/{id}/install` | token | `202` with a download. Optional body `{"library": "<path from /v1/libraries>"}` (providers with `install_library` only, otherwise `501 not_supported`; `400 unknown_library`). Without it, a provider may ask which library through a [prompt](#prompts): the download is then `install_requested` with `prompt_id` until it is answered (Steam with `--steam-library-install manifest` and several libraries). `409 already_installed`, `503 provider_unavailable` when the client cannot be reached. Idempotent while pending. |
| `POST /v1/games/{provider}/{id}/cancel` | token | `202` with the download as it is after the cancel: `not_installed` when the request was dropped, `uninstalling` while the store client removes a partial download. Cancels an install that is `install_requested`, `queued`, `downloading` or `paused`; `409 not_downloading` otherwise (`409 busy` for the update of an installed Steam game, which would uninstall it); `501 not_supported` without the `cancel` capability. Idempotent while cancelling. |
| `POST /v1/games/{provider}/{id}/pause`, `.../resume` | token | `202` with the download. Providers with the `pause` capability only (none today: Steam has no documented command for it), `501 not_supported` otherwise. |
| `POST /v1/games/{provider}/{id}/update` | token | `202` with the download, for a game in `update_required`. Providers with the `update` capability only (none today), `501 not_supported` otherwise. |
| `POST /v1/games/{provider}/{id}/uninstall` | token | `202`. `409 not_installed` / `busy`. |
| `POST /v1/games/{provider}/{id}/launch` | token | `202` `{"pending": {...}, "sunshine_app": "Sunlight", "running": [...]}`: queues the game for `sunlight launch`; then start a stream of that Sunshine app. Optional body `{"timeout_seconds": 30}`: how long the request waits for the stream (10 s to 10 min, default 2 min). `running` lists the sessions of other games: Sunshine resumes a running app rather than starting a new one, so quit it first. `sunshine_app_status` (`missing` or `wrong_command`) is added when Sunshine has no working `Sunlight` app: the game is queued but cannot start. `409 not_installed` / `busy`. |
| `DELETE /v1/games/{provider}/{id}/launch` | token | Drops the queued launch of this game (the user gave up), so a later stream of the `Sunlight` app does not start it: `200 {"pending": {...}}`, event `game.launch_cancelled`. `409 not_pending` when no launch of this game is queued. |
| `POST /v1/games/{provider}/{id}/stop` | token | `200` `{"stopped": n}`. `409 not_running`. |
| `POST\|DELETE /v1/games/{provider}/{id}/favorite` | token | Marks or unmarks a favorite, for every client of this PC: `200 {"provider", "id", "name", "favorite", "hidden"}`, event `marks.updated`. |
| `POST\|DELETE /v1/games/{provider}/{id}/hidden` | token | Hides or shows a game, same answer and event. Hidden games stay in `/v1/games` with `"hidden": true`; filter them out with `hidden=false`. |
| `GET /v1/activity` | token | `{"sessions": [...]}`: the play history, most recent first (sessions started with `sunlight launch` that lasted at least 30 s). Query: `provider=`, `id=` (with `provider`), `limit=` (default 50, at most the 200 kept). |
| `GET /v1/sessions` | token | `{"sessions": [...], "pending": {...}}`: games started by `sunlight launch` and the queued launch. A session has `ready` (the game is on screen, see [Game ready](#game-ready)), with `ready_at` and `ready_reason` once true. |
| `GET /v1/downloads` | token | `{"downloads": [...]}`: requested, queued, downloading, paused, uninstalling. A download the store client makes for another game (a Steam runtime installed before the game) has `"dependency": true` and `"dependency_of": "<game id>"` when known: show it under that game, or hide it. A `hint` (with its `hint_code`) explains a download that waits, in the client's language (see [Languages](#languages)). |
| `GET /v1/events` | token | Server-Sent Events, see below. |
| `GET /v1/games/{provider}/{id}/artwork/{kind}` | token | Local artwork of a custom game (`portrait`, `portrait_clean`, `hero`, `logo`, `header`, `icon`); games carry this URL instead of the file path. |
| `GET /v1/sunshine` | token | Whether Sunshine works and can be restarted now, see [Restarting Sunshine](#restarting-sunshine). `501 not_supported` when Sunshine was not found. |
| `POST /v1/sunshine/restart` | token | `202 {"state": "restarting"}`, then `sunshine.status` and `sunshine.restarted`. `409 sunshine_busy` (localized `message`, and `busy_code`) while a client streams, a stream starts, Sunshine runs an app or a game session runs; `409 sunshine_restarting` during a restart; `501 not_supported` without a restart method. |
| `GET /v1/libraries` | token | Install locations and disk space, lighter than `/v1/system`: `{"libraries": [...], "disks": [...], "total_bytes", "free_bytes", "used_bytes"}`. A library has `provider`, `path`, `label`, `total_bytes` and `free_bytes` (of its disk), `used_bytes` (its installed games), `disk_id`, `games`, `error`. `disks` lists each disk once, `{"id", "total_bytes", "free_bytes", "used_bytes", "libraries": [paths]}`, and the totals add the disks up. |
| `GET /v1/prompts` | token | `{"prompts": [...]}`: the open [prompts](#prompts), oldest first. |
| `GET /v1/prompts/{id}` | token | One prompt, open or closed within the last hour. `404 prompt_not_found`. |
| `POST /v1/prompts/{id}/answer` | token | Body `{"option": "<option id>"}`. `200` with the answered prompt. `400 invalid_option` (unknown or disabled option), `404 prompt_not_found`, `409 prompt_closed` (answered by another client, cancelled or expired). The first answer wins. |
| `POST /v1/prompts/{id}/cancel` | token | `200` with the cancelled prompt; the operation that asked is aborted (an install request is dropped: `install.cancelled`). `404 prompt_not_found`, `409 prompt_closed`. |
| `GET /v1/system` | token | Version, platform, uptime, libraries with free/total bytes, per-provider status (`providers.steam`: root, launcher, owned source and count, user). |

"token" in the Auth column means a paired device: a bearer token, or a client certificate paired with Sunshine ([Sunshine pairing](#sunshine-pairing)); a web UI session also works. A provider without a capability answers `501 not_supported`; an unknown provider `404 unknown_provider`.

`api_version` only changes when something is renamed or removed. Additions are backward compatible (new endpoints, new optional fields, new event types) and listed in `features` of `/v1/info`, so a client can check for one before using it:

| Feature | Adds |
| --- | --- |
| `unpair` | `DELETE /v1/pair`. |
| `release_date_iso` | `details.release_date_iso` and `details.release_year`. |
| `activity` | Play history: `activity` on games, `GET /v1/activity`, event `activity.updated`; `/v1/games` `sort`, `limit`, `played`, `state`, and `total`. |
| `libraries` | `GET /v1/libraries`; `used_bytes` and `disk_id` on libraries (also in `/v1/system`). |
| `launch_options` | Launch body `{"timeout_seconds"}`, `running` in the launch answer, `DELETE .../launch`, event `game.launch_cancelled`. |
| `pair_denied` | Error codes `pair_denied`, `pair_expired`, `pair_not_found` on `GET /v1/pair/{id}` (all `404`, before: `not_found`); event streams of a revoked device are closed. |
| `pair_cancel` | `DELETE /v1/pair/{id}`. |
| `sunshine_pairing` | Present only while Sunshine's certificate is served and its paired clients can be read: client-certificate authentication, `GET /v1/me`, `tls_source`, `409 sunshine_paired` on `DELETE /v1/pair`. See [Sunshine pairing](#sunshine-pairing). |
| `marks` | `favorite` and `hidden` on games, `POST\|DELETE .../favorite` and `.../hidden`, event `marks.updated`, `/v1/games` `favorite` and `hidden` filters. |
| `shortcuts` | Built-in `system` provider with the `desktop` and `steam-bigpicture` shortcuts, `kind` on games, `GET /v1/shortcuts`, `/v1/games` `kind` filter. See [Shortcuts](#shortcuts). |
| `sunshine_restart` | `GET /v1/sunshine`, `POST /v1/sunshine/restart`, events `sunshine.status` and `sunshine.restarted`. See [Restarting Sunshine](#restarting-sunshine). |
| `prompts` | `GET /v1/prompts`, `GET /v1/prompts/{id}`, `POST .../answer` and `.../cancel`, events `prompt.created` and `prompt.closed`, `prompts` in the SSE snapshot, `prompt_id` on downloads. See [Prompts](#prompts). |
| `game_ready` | Event `game.ready`, `ready`, `ready_at` and `ready_reason` on sessions, `--ready-timeout`. See [Game ready](#game-ready). |
| `game_ready_probes` | Ready probes (`fullscreen`, `window`, `image`, `log`, `command`) set per provider and per game, `/v1/manage/games/{provider}/{id}/ready` and the reference image endpoints, reasons `image`, `log` and `command`, `detection` on sessions and `game.ready`, and `timeout` meaning that detection gave up (offer to show the stream, do not reveal it). See [Game ready](#game-ready). |
| `localized_texts` | Download hints (`install.attention` included) and prompt texts in the client's language: `?lang=`, then `Accept-Language`, then `--language`, on every endpoint and on the event stream; `hint_code` on downloads. See [Languages](#languages). |
| `cancel` | `POST .../cancel`, `.../pause`, `.../resume`, `.../update`, install `{"library"}`, capabilities `cancel`, `pause`, `update`, `install_library`, event `install.cancelled`. |

```json
POST /v1/games/steam/1145360/cancel
202 {"provider": "steam", "id": "1145360", "name": "Hades", "state": "uninstalling",
     "progress": {"bytes_downloaded": 5617283945, "bytes_total": 11234567890, "percent": 50, "speed_bps": 0},
     "requested_at": "2026-11-28T18:00:00Z", "updated_at": "2026-11-28T18:00:00Z"}
```

Every `token` endpoint also accepts a web UI session (cookie). The web UI uses these extra endpoints, which accept only a web session, never a bearer token:

| Method & path | Description |
| --- | --- |
| `POST /v1/web/login` | `{"password"}` sets the session cookie and returns `{"csrf", ...}`. No auth. `401 bad_password`, `429 too_many_requests` while locked, `503 no_password`. |
| `POST /v1/web/logout` | Ends the session. |
| `GET /v1/web/session` | The current session (`csrf`, address, creation time), `401` without one. |
| `POST /v1/web/password` | `{"current", "new"}`: changes the password and ends every session. |
| `GET /v1/manage/pairings` | Pending pairing requests. |
| `POST /v1/manage/pairings/approve` | `{"pin", "id"}`: approves a request, like `sunlight pair approve`. |
| `POST /v1/manage/pairings/{id}/deny` | Rejects a request. |
| `GET /v1/manage/clients`, `DELETE /v1/manage/clients/{id}` | Lists and revokes paired devices. |
| `GET /v1/manage/logs` | `{"lines": [...]}`: the last log lines kept in memory. |
| `GET /v1/manage/settings` | The running configuration, secrets redacted. |
| `GET /v1/manage/sunshine/app` | Whether Sunshine has the generic app (`--sunshine-app`) whose command is `sunlight launch`: `{"status": "ok" \| "missing" \| "wrong_command" \| "unknown", "name", "file" (apps.json), "command", "other_name" (an app with another name that runs it), "expected" (the entry to add), "writable", "error"}`. Without it no game can start: the web UI shows a banner on every page. |
| `POST /v1/manage/sunshine/app` | Adds that app to Sunshine's apps.json (or fixes the command of the app with that name), keeping the other apps and a backup `apps.json.bak-sunlight-<time>`. Answers `{"check", "backup", "restart_needed": true}`: Sunshine loads it when it restarts, or when an app is saved from its web UI. |
| `GET /v1/manage/providers` | `{"definitions": [{"definition", "effective", "saved", "games", "warnings", "error", "form", "entry_ids"}], "types": [{"name", "label", "description"}], "forms": {"": form, "<type>": form}}`. `effective` has the type defaults applied; `form` describes the settings form of a definition and `forms` the one of a new definition per type (see [Settings forms](#manual-games-and-custom-providers)); `entry_ids` are the ids of `definition.games`, in order. |
| `GET\|PUT\|DELETE /v1/manage/providers/{id}` | Read, save (the body is the definition; `400` with the reason when invalid, `409` for a built-in id) or delete a definition. |
| `POST /v1/manage/providers/preview` | Run a definition without saving it: `{"games", "warnings", "commands", "effective"}`. |
| `POST /v1/manage/providers/{id}/games` | Add a game entry (`id` from the name when missing). |
| `GET\|PUT\|DELETE /v1/manage/providers/{id}/games/{game}` | Read or save a game entry (an override for a scanned game); delete removes the entry, and hides a scanned game. |
| `GET /v1/manage/games/{provider}/{id}/media` | What the sources offer for a game: `{"game", "automatic" (artwork without the user's choice), "override", "defaults" (ids from the provider), "steamgriddb" and "igdb" ({"enabled", "game", "error"}), "candidates": [{"kind", "url", "thumb", "width", "height", "source", "style"}], "kinds"}`. `kind` is one of `kinds` (`portrait`, `portrait_clean`, `hero`, `logo`, `header`, `icon`); `portrait_clean` candidates are SteamGridDB's `no_logo` grids (and a local one of a custom game). `?steamgriddb_id=` and `?igdb_id=` preview another game (0: automatic). |
| `PUT /v1/manage/games/{provider}/{id}/media` | Save the choice: `{"steamgriddb_id", "igdb_id", "artwork": {"portrait", "portrait_clean", "hero", "logo", "header", "icon"}}` (missing fields go back to automatic; images are https URLs or images the provider gives for the game, of any kind: a regular cover can be chosen as `portrait_clean`). Answers `{"game", "override"}` and sends `artwork.updated`. |
| `POST /v1/manage/games/{provider}/{id}/media/refresh` | Look the artwork and metadata of the game up again. |
| `GET /v1/manage/games/{provider}/{id}/ready` | Ready detection of a game: `{"default" (the provider's), "override" (the game's own, `null` when none), "effective" (what a launch uses, defaults filled), "timeout_seconds", "probe_types"}`. See [Game ready](#game-ready). |
| `PUT\|DELETE /v1/manage/games/{provider}/{id}/ready` | Save the game's own ready configuration (the body, as `ready` above; `400 invalid_ready` with the reason, including a reference image that cannot be read), or go back to the provider's. Answers as `GET`. Kept in `overrides.json`, apart from the artwork choice. |
| `POST /v1/manage/games/{provider}/{id}/ready/test` | Check a configuration now (the body, else the saved one): `{"display", "display_error", "probes": [{"type", "matched", "score", "threshold", "note", "error"}]}`. Image probes against the current screen, log probes against the whole file, commands run once; probes on the game's own windows need its processes and only report a `note`. |
| `POST /v1/manage/ready/grab` | Capture the PC's screen for the crop step: `{"grab_id", "width", "height", "image" (PNG data URL, at most 1280 px)}`, kept 15 minutes. `409 no_display` when the server cannot see the display. |
| `POST /v1/manage/ready/upload` | The same from a screenshot (PNG or JPEG body). |
| `POST /v1/manage/games/{provider}/{id}/ready/reference` | Save a part of a grab as a reference image of the game: body `{"grab_id", "region": {"x", "y", "w", "h"}}` (fractions), answer `{"image" (its name, for an image probe), "region", "preview"}`. `404 grab_not_found` when the grab expired. |
| `GET /v1/manage/ready/images/{name}` | A stored reference image. |
| `GET /v1/manage/media/search?source=steamgriddb\|igdb&q=` | `{"results": [{"id", "name", "year", ...}]}`. |
| `GET\|PUT /v1/manage/services` | Which service keys are set (`{"steamgriddb_api_key": {"set", "source", "hint"}, "igdb_client_id": ..., "igdb_client_secret": ...}`, secrets shown as their last 4 characters); `PUT` with any of those fields (a string, `""` removes) checks and saves them. `400` with the service's answer when rejected, `409` for a value set by flag. |
| `GET\|POST /v1/manage/mcp-tokens`, `DELETE /v1/manage/mcp-tokens/{id}` | List, create (`{"name"}`: returns the secret once and the certificate fingerprint) and revoke MCP tokens. |

A game:

```json
{
  "provider": "steam", "id": "1145360", "name": "Hades", "kind": "game", "steam_appid": 1145360,
  "installed": false, "owned": true, "state": "downloading", "running": false,
  "size_on_disk": 2147483648, "install_dir": "/mnt/games/SteamLibrary/steamapps/common/Hades",
  "library": "/mnt/games/SteamLibrary", "library_label": "Games", "install_size": 11234567890, "build_id": "16012345",
  "last_played": "2024-11-26T05:46:40Z", "playtime_minutes": 1234, "favorite": true,
  "activity": {"last_played": "2026-11-28T21:40:00Z", "last_session_seconds": 5400, "total_seconds": 72000, "sessions": 14},
  "categories": ["Action", "Indie", "RPG"], "tags": ["Single-player", "Full controller support", "Favorites"],
  "artwork": {
    "portrait": "https://cdn.cloudflare.steamstatic.com/steam/apps/1145360/library_600x900.jpg",
    "portrait_clean": "https://cdn2.steamgriddb.com/grid/....png",
    "hero": ".../library_hero.jpg", "logo": ".../logo.png", "header": ".../header.jpg", "icon": "..."
  },
  "progress": {"bytes_downloaded": 5617283945, "bytes_total": 11234567890, "percent": 50,
               "speed_bps": 31457280, "eta_seconds": 178}
}
```

`favorite` and `hidden` are the user's marks (omitted when false): set through Sunlight from any client, or else the provider's own (Steam's Favorites and Hidden collections). `activity` is Sunlight's play history of the game, present once it was played through `sunlight launch` for at least 30 s: end of the last session, its length, total time and number of sessions. `last_played` is the most recent of the provider's date (Steam) and the history; `playtime_minutes` is the provider's play time (Steam already counts the sessions started through Sunlight), or the history's total when the provider has none. Steam may know a play time without a date (games last played before Steam kept dates): then `playtime_minutes` is set and `last_played` is missing. Clients should show "date unknown" there, not "never played"; the `played` filter counts such a game as played.

- `library_label` names `library` for people: the scan folder's label for emulators ("Switch"), the label of a Steam library when it has one, else the library path.
- `platform_name` is `platform` for people ("Nintendo Switch" for `switch`).
- `install_size` estimates, in bytes, the disk space needed by a game that is not installed. With the local owned list, Steam takes it from the depots for this OS in its app cache. Clients can show it as the size before an install; it is omitted when unknown.

Sizes are raw bytes. Use decimal units to show them (see [Languages](#languages)).

`GET /v1/games/{provider}/{id}` adds `details` (below). `release_date` is the date as the source displays it, in the requested language. `release_date_iso` is the same date as `YYYY-MM-DD`, or `YYYY-MM` / `YYYY` when the source only gives that, and `release_year` its year; both are omitted when the date cannot be read ("Coming soon"). They come from IGDB's timestamp, or are read from the displayed date (Steam store in English, French, German, Spanish, Italian, Portuguese; a date typed in a custom game, such as `2020-09-17` or `17/09/2020`).

```json
"details": {
  "short_description": "...", "description": "plain text", "description_html": "...",
  "developers": ["Supergiant Games"], "publishers": ["Supergiant Games"],
  "genres": ["Action", "Indie", "RPG"], "features": ["Single-player", "Full controller support"],
  "release_date": "17 Sep, 2020", "release_date_iso": "2020-09-17", "release_year": 2020, "website": "...", "required_age": 0, "controller_support": "full",
  "platforms": ["windows", "mac"], "metacritic": {"score": 93, "url": "..."},
  "screenshots": [{"thumbnail": "...", "full": "..."}], "movies": [{"name": "...", "thumbnail": "...", "mp4": "...", "hls": "..."}],
  "source": "steam-store", "language": "fr", "fetched_at": "2026-11-28T10:00:00Z"
}
```

A session:

```json
{"id": "40a478e645e7bc6f", "provider": "steam", "game_id": "570", "name": "Dota 2",
 "state": "running", "pid": 2037, "started_at": "2026-11-30T20:10:00Z",
 "stream": {"app_name": "Sunlight", "width": 2560, "height": 1440, "fps": 120, "hdr": true},
 "ready": true, "ready_at": "2026-11-30T20:10:21Z", "ready_reason": "fullscreen",
 "detection": {"match": "any", "elapsed_ms": 21040,
   "probes": [{"type": "fullscreen", "matched": true, "checks": 81, "state": "fullscreen"}]}}
```

Session states: `starting`, `running`, `stopping`, `orphaned` (runner gone without reporting the end), and `ended` in `game.stopped` (older servers keep the last live state there: test `ended_at`). Ended sessions carry `ended_at`, `end_reason` (`exited`, `stopped`, `failed`), `exit_code` and `error`. A failed session whose cause is known also has `error_code`, which stays the same in every language, and its `error` is then rendered in the client's language (`lang=`, else `Accept-Language`, else `--language`):

- `steam_not_responding`: the Steam client did not log the launch command within `--steam-ack-timeout` (25 s). The client still runs but no longer handles commands.
- `steam_logged_off`: the same, and Steam's connection log ends logged off.
- `start_timeout`: the client took the command, but the game processes did not appear in time (3 min).
- `steam_waiting_user`: the same, while Steam was waiting for an answer on the PC (see `attention` below).

**Attention.** While a Steam launch is `starting`, the runner follows Steam's console log. Steam may wait more than 3 s for an answer on the PC: Spacewar shows its licence agreement (EULA) in a dialog on the display. The session then gets:

- `attention_code`: `steam_waiting_user`;
- `attention_detail`: Steam's name for the step (`ShowEula`, or another one);
- `attention`: a text in the client's language, e.g. "Steam attend l'acceptation du contrat de licence du jeu sur le PC : affichez le stream pour répondre.".

An event `game.attention` (the session) is sent when this state is set, and again when it is cleared (the dialog was answered, or the game started). Clients should show the text and offer to reveal the stream, because the dialog is on the streamed display and can be answered from there. Sunlight never answers a licence agreement for the user. Steam does not resume the launch once the user accepts the agreement: it logs nothing more, and only records the acceptance in the user's `localconfig.vdf` (key `<appid>_eula_<n>`). When that key appears while the launch waits, the runner sends the launch command again (once), clears the attention, and gives the game a new start timeout. It does the same if Steam logs the end of the wait but then stays silent about the game for 15 s with no game process. If nobody answers, the launch fails at the start timeout with `error_code` `steam_waiting_user`. `attention_detail` stays on the ended session.

Example: "Steam n'a pas lancé le jeu : le client Steam ne répond plus aux commandes. Redémarrez Steam sur le PC, puis réessayez." `ready` is `false` until the game is on screen; `ready_at`, `ready_reason` (`fullscreen`, `window`, `image`, `log`, `command`, `immediate`, or `timeout` when detection gave up) and `detection` are omitted until then.

Disk space (`GET /v1/libraries`):

```json
{"libraries": [{"provider": "steam", "path": "/home/steamheadless/.local/share/Steam", "total_bytes": 500107862016,
                "free_bytes": 120034123776, "used_bytes": 210453397504, "disk_id": "2049", "games": 12},
               {"provider": "steam", "path": "/mnt/games/GameLibrary/Steam", "label": "Games", "total_bytes": 4000787030016,
                "free_bytes": 1820000000000, "used_bytes": 1500000000000, "disk_id": "2065", "games": 48}],
 "disks": [{"id": "2049", "total_bytes": 500107862016, "free_bytes": 120034123776, "used_bytes": 210453397504,
            "libraries": ["/home/steamheadless/.local/share/Steam"]}, {"id": "2065", "...": "..."}],
 "total_bytes": 4500894892032, "free_bytes": 1940034123776, "used_bytes": 1710453397504}
```

A play history entry (`GET /v1/activity`, `activity.updated`):

```json
{"session_id": "40a478e645e7bc6f", "provider": "steam", "game_id": "570", "name": "Dota 2",
 "started_at": "2026-11-28T20:10:00Z", "ended_at": "2026-11-28T21:40:00Z", "seconds": 5400, "end_reason": "exited",
 "stream": {"app_name": "Sunlight", "width": 2560, "height": 1440, "fps": 120, "hdr": true}}
```

States: `not_installed`, `install_requested` (URI sent, Steam has not written a manifest yet; with `prompt_id` while a prompt asks where to install), `queued`, `downloading`, `paused`, `update_required`, `uninstalling`, `installed`.

Events (`event:` line; `data:` is `{"id", "type", "time", "data"}`). Game references use `provider` (it was `store` before API version 2):

| Type | Data |
| --- | --- |
| `snapshot` | First event of every connection: `{"downloads": [...], "sessions": [...], "prompts": [...]}` (`prompts`: the open prompts). |
| `install.requested` | Download. |
| `install.attention` | Download with a `hint`: no reaction from Steam 30 s after the request (2 minutes after the client restart for an install into a chosen library), the client probably shows a dialog. |
| `download.state` | `{provider, id, name, from, to}` (plus `dependency`, `dependency_of` for a runtime installed for a game). |
| `download.progress` | Download (sent when the byte counters move). |
| `install.finished`, `uninstall.requested`, `uninstall.finished` | `{provider, id, name}` (plus `dependency`, `dependency_of`). |
| `install.expired` | Request without a reaction after 15 minutes. |
| `install.cancelled` | `{provider, id, name}`: an install was cancelled through the API. Sent at once when a request Steam had not picked up is dropped, and when the partial download has disappeared otherwise (no `uninstall.finished` then). |
| `library.changed` | none: refetch `/v1/games`. |
| `artwork.updated` | `{provider, id, name, artwork}`: SteamGridDB artwork found; refetch the game. |
| `metadata.updated` | `{provider, id}`: categories or tags of a game changed; refetch it (or `/v1/games`). |
| `pairing.requested` | `{id, name, expires_at}`: a device asks to pair (the web UI shows it). |
| `game.launch_requested` | Pending launch. |
| `game.launch_cancelled` | Pending launch dropped by `DELETE .../launch`. |
| `game.starting`, `game.started`, `game.stopping`, `game.stopped` | Session. In `game.stopped`, `state` is `ended`. |
| `game.attention` | Session, whenever `attention_code` is set or cleared: the launch waits for an answer on the PC. See the session states under [API](#api). |
| `game.ready` | Session (as in `game.started`, now with `ready`, `ready_at`, `ready_reason`, `detection`) plus `reason`: `fullscreen`, `window`, `image`, `log`, `command` or `immediate` (the game is on screen: drop the loading screen), or `timeout` (detection gave up: offer a **Show anyway** button instead). Sent once per session, after `game.started` except for `timeout` (a game whose processes take longer than the deadline to appear). See [Game ready](#game-ready). |
| `activity.updated` | `{provider, id, name, activity, session}`: a session that counts (30 s or more, exited or stopped) was added to the play history; `activity` is the game's new summary, `session` the history entry. |
| `marks.updated` | `{provider, id, name, favorite, hidden}`: a client marked or unmarked a favorite, or hid or showed a game. |
| `prompt.created` | `{prompt}`: a provider asks a question (the whole prompt object under `prompt`). |
| `prompt.closed` | `{id, state, answer}`: the prompt was answered (`answer` is the option id), cancelled or expired. Close its dialog; when another device answered, say so. |
| `sunshine.status` | The Sunshine status (as `GET /v1/sunshine`: `state`, `reason`, `reason_code`, `can_restart`, ...) each time the state, the reason or the restart possibility changes (checked every 10 s, and at each `GET /v1/sunshine`). |
| `sunshine.restarted` | `{ok, error}`: a restart asked through the API ended (`ok`: Sunshine answers again). |

A `: ping` comment is sent every 15 s.

### Prompts

A provider can ask the user a question in the middle of an operation, today the Steam library of an install. Every client sees it (`GET /v1/prompts` on connect, then `prompt.created` and `prompt.closed`), and the first valid answer wins: a device, the web session or an assistant (MCP `answer_prompt`). The operation waits; a cancelled prompt aborts it, and so does an unanswered prompt after 10 minutes (`expired`).

```json
{"id": "5b5ae12ca249319b", "provider": "steam", "game_id": "1145360", "game_name": "Hades",
 "kind": "choice", "title": "Où installer Hades ?", "message": "Taille estimée : 15 Go.",
 "options": [
   {"id": "/home/steamheadless/.local/share/Steam", "label": "/home/steamheadless/.local/share/Steam", "detail": "412 Go libres", "recommended": true},
   {"id": "/mnt/small/SteamLibrary", "label": "Small (/mnt/small/SteamLibrary)", "detail": "8 Go libres",
    "disabled": true, "disabled_reason": "Espace insuffisant : 15 Go nécessaires"}],
 "created_at": "2026-11-29T20:10:00Z", "expires_at": "2026-11-29T20:20:00Z", "state": "open"}
```

- `kind`: `choice` (pick one option) or `confirm` (options `ok` and `cancel`; answering `cancel` is an answer, unlike `POST .../cancel`).
- `state`: `open`, `answered` (with `answer`, the option id), `cancelled`, `expired`.
- Options: `label`, optional `detail`, `recommended` (focus it or list it first), `disabled` with `disabled_reason` (grey it out; answering it gives `400 invalid_option`).
- Titles, messages, option labels and details are in the client's language (see [Languages](#languages)); with MCP, in the server `--language`. `game_id` and `game_name` are set when the question is about a game: show it on that game's page and download card too (the download has the same `prompt_id`).

## Web UI

Open `https://<pc>:47900/` from the LAN (the same network filter as the API applies). The browser warns about the self-signed certificate; compare the fingerprint shown in the logs, or in **System**, before accepting it.

- **Password.** A single admin password. Set it with `--web-password` (or `SUNLIGHT_WEB_PASSWORD_FILE` in Docker); otherwise one is generated on the first start and printed once in the logs. Change it from **Settings**, or on the PC with `sunlight web reset-password` (prints a new random one) or `echo 'new password' | sunlight web set-password`. Both end every web session.
- **Pages.** Library (search, provider and install filters, category and tag chips, covers with state and progress, **+ Add game**), game page (artwork, description, screenshots, trailer or videos, rating, source link, categories, tags, the Launch / Stop / Install / Uninstall / Edit / Remove or Hide actions the provider supports, **Artwork** to choose the images and the SteamGridDB and IGDB games, and **Ready detection** to set how Sunlight knows the game is on screen, with a screen grab or screenshot to crop a reference image and a test), Artwork and sources (images offered per kind, grouped by source with a source filter, game search per source), Providers (quick actions to add a game by hand, an emulator or a known program; for each definition a settings form with its folders, its games added by hand and a live preview, plus a JSON tab), Activity (sessions, queued launch, downloads), Devices (approve a pairing with the PIN shown on the device, reject, revoke), System, Logs, Settings (configuration, password, SteamGridDB and IGDB keys, MCP tokens). Live updates come from the event stream.
- **Launch** queues the game and waits for a Sunshine stream of the `Sunlight` app, as Moonshine's launch does: start the stream from a Moonlight / Moonshine client.

Security: the password is stored as PBKDF2-SHA256 (600,000 iterations). A login sets a random session cookie (`HttpOnly`, `Secure`, `SameSite=Strict`) that expires after 7 days without use; requests that change something must also send the session's CSRF token in `X-Sunlight-CSRF`. Five wrong passwords within 10 minutes lock the login for 10 minutes. Pages are served with a strict Content Security Policy (no inline script, no third-party script) and `frame-ancestors 'none'`. The UI is plain HTML, CSS and JavaScript embedded in the binary, with no build step.

## Restarting Sunshine

Sunshine can get stuck while still answering: on Mewenn (2026-11-30, Sunshine 2026.906) every launch failed, Moonlight reported "Malformed XML", and Sunshine's log said `Error: Property tree is empty. Probably, control flow got interrupted by an unexpected C++ exception. This is a bug in Sunshine.` while `/serverinfo` still answered. Restarting Sunshine fixed it. Sunlight tells the clients, and restarts it when asked, so nobody needs the PC.

`GET /v1/sunshine`:

```json
{"state": "unhealthy", "reason": "Sunshine est bloqué sur une erreur interne (depuis 15:50) : le lancement d'un jeu échoue tant qu'il n'a pas redémarré.",
 "reason_code": "internal_error", "last_error_at": "2026-11-30T15:50:41.134+01:00", "can_restart": true}
```

- `state`: `ok`; `unhealthy` (it answers but is broken); `down` (its HTTP port, `port` in `sunshine.conf`, does not answer); `restarting` (Sunlight restarts it).
- `reason_code`: `ok`, `internal_error`, `bad_answer`, `not_answering` or `restarting`, and `reason` the text in the client's language (see [Languages](#languages)).
- How it is detected:
  - `http://127.0.0.1:<port>/serverinfo` (Sunshine's unpaired view, no certificate): no answer is `down`, an answer that is not Sunshine's XML is `bad_answer`.
  - The end of Sunshine's log (`log_path`): an internal error (`Property tree is empty`, `unexpected C++ exception`) in the last 15 minutes is `internal_error`, with `last_error_at`.
  - The error is cleared by a stream started after it (`New streaming session started`, `CLIENT CONNECTED`) or by a restart; Sunshine also rewrites its log when it starts.
- `can_restart` is false while Sunshine must not restart; `busy_reason` (localized) and `busy_code` then say why:
  - `streaming`: a Moonlight client streams (Sunshine's UDP ports `port` + 9, 10, 11 are bound, or its log says so);
  - `stream_starting`: an RTSP connection on `port` + 21;
  - `stream_unknown`: neither the sockets nor the log can be read;
  - `sunshine_app`: Sunshine runs an app (a child process of the process listening on its port, or `currentgame` in `/serverinfo`);
  - `sunshine_app_unknown`: neither can be seen;
  - `game_running` / `game_starting`: a Sunlight session runs, or a launch waits for Sunshine;
  - `restarting`;
  - `not_supported`: no restart method.

`POST /v1/sunshine/restart` checks the same conditions, answers `202`, publishes `sunshine.status` (`restarting`), runs `--sunshine-restart-cmd`, waits until `/serverinfo` answers again (90 s at most), then publishes `sunshine.status` and `sunshine.restarted` `{ok, error}`.

- **No game is ended.** A restart stops Sunshine's own processes only, and Sunlight refuses while Sunshine runs an app, so a running game or `sunlight launch` is never killed. Sunlight and the Steam client run in their own units.
- **Restart method.** On steam-headless, Sunshine is the system unit `steam-headless-sunshine`, and its user (the one Sunlight runs as) may restart it. With Sunshine's packages it is the user unit `sunshine`.
- **Windows.** Sunlight restarts the `SunshineService` service when its account has the right to stop and start it. A normal user account does not, so restarts are not supported there unless Sunlight runs as an administrator or `--sunshine-restart-cmd` is set.

The web UI shows the state on the System page, with a **Restart Sunshine** button.

## Languages

The texts Sunlight writes for people are sent in the client's language: download hints (also in `install.attention` and the other download events), prompt titles, messages, option labels, details and disabled reasons, and a session's `error` and `attention`. Sizes in these texts use decimal units: 1 GB is 10^9 bytes ("6,5 To libres"), as Apple platforms, Steam and disk makers show them. A client that formats `*_bytes` fields itself should use decimal units too, e.g. `ByteCountFormatter` with `.file` on Apple platforms, so that its numbers match these texts. Each request picks a language the same way game details do: `?lang=fr`, else the first supported language of `Accept-Language` (in its order, `q=0` left out), else `--language`, else English. The event stream picks it once, from the `GET /v1/events` request, for its snapshot and every event. Supported: `en` and `fr` (`fr-FR`, `fr_CA`... count as `fr`); others fall back as above.

Machine-readable fields do not change with the language: states, ids, `prompt_id`, option `id`s, and `hint_code`, the message key of a hint (`steam.restart_waiting`, `steam.remove_waiting`, `steam.attention_dialog`, `steam.stub_attention`, `steam.restarting`, `steam.removing`, `steam.dependency_first`), for clients that want their own wording. The Sunshine status has `reason_code` and `busy_code` the same way. Library labels and paths in prompts, game names and texts written by custom provider definitions are shown as they are. MCP tools use `--language`; the logs stay in English.

Example, `Accept-Language: fr-FR` while a Moonlight stream runs:

```json
{"provider": "steam", "id": "1903340", "name": "Clair Obscur: Expedition 33", "state": "uninstalling",
 "hint": "Steam redémarrera pour supprimer le jeu, sans fenêtre de confirmation, dès qu'aucun jeu ni stream ne sera en cours (un client Moonlight est en stream sur Sunshine).",
 "hint_code": "steam.remove_waiting", ...}
```

## How installs work, and the open questions

- **Reaching the client from a sidecar.** Sunlight never needs to share a process namespace with Steam. The chosen path is the agent: the same binary, started inside steam-headless, receives URIs over a Unix socket in a shared volume and runs `steam <uri>` there, which is the documented way to hand a URI to a running client. Tested between two Linux containers with a fake `steam`. The alternative `pipe` mode writes the URI to `~/.steam/steam.pipe`, the FIFO the Linux client reads commands from. It needs no agent, but the format of that pipe is undocumented, so it is experimental.
- **Install dialog.** `steam://install/<appid>` most likely opens Steam's install dialog (library folder and shortcuts) instead of starting right away. Sunlight handles both cases: the download shows as `install_requested`, and after 30 s without a manifest it publishes `install.attention` with a hint so Moonshine can tell the user to confirm on the PC. To make it hands-free, set a confirm command, for example with xdotool on the steam-headless display (`xdotool search --sync --onlyvisible --name "^Install" windowactivate --sync key Return`). The window title still needs checking on the real client. Uninstall works the same way with `--steam-uninstall dialog`; the `restart` mode avoids the dialog (see [Uninstalling without Steam's dialog](#uninstalling-without-steams-dialog)).
- **Library choice.** See [Installing into a chosen library](#installing-into-a-chosen-library).
- **Download progress.** The client does not rewrite the app manifest while it downloads (seen on steam-headless: `StateFlags` 1026 and no counters until the final manifest). Sunlight reads `logs/content_log.txt`: `update started : download 0/<bytes>, ... stage 0/<bytes>` gives `bytes_total` and `bytes_to_stage`, the `App update changed` lines the phase (downloading, verifying, committing count as downloading; verifying and committing as 100 %), `update canceled` / `(Suspended)` a queued download, and `finished update` the end. The bytes done come from the allocated size of `steamapps/downloading/<appid>` (Steam preallocates the files at their full size; on ZFS the space is only allocated as data arrives), scaled from staged to downloaded bytes, which gives `speed_bps` and `eta_seconds`. Where the filesystem allocates preallocated files up front (ext4, NTFS), the `Current download rate` lines (about once a minute) are integrated instead, capped at 99 %. Runtimes the client installs first (`missing required app` in the log) are dependencies of the game; the game shows `queued` with a hint meanwhile.
- **Steam Web API key.** Optional. Without it, the owned list only contains games used or installed on this PC with this account.

### Installing into a chosen library

Steam has no documented way to install a game into a given library: `steam://install/<appid>` opens the client's install dialog, which preselects the last library used (`LastInstallFolderIndex` in the user's `localconfig.vdf`) and waits for a click on the PC. Nobody may be at the PC: the dialog then stays open, and the install waits.

With `--steam-library-install manifest`, Sunlight does this instead (off by default, and `install_library` stays false without it, because it restarts the Steam client):

1. Several libraries (from `libraryfolders.vdf`, unreadable disks left out): an install without `{"library"}` opens a `choice` prompt, "Où installer <jeu> ?" / "Where to install <game>?", one option per library (id = path; the label adds the Steam library label), free space as detail, the client's default library recommended (`LastInstallFolderIndex`, else the one with the most free space), libraries too small disabled when the size is known (public depots of the app for this OS in `appinfo.vdf`, Windows depots on Linux when there is no Linux one). One library: no prompt.
2. On the answer (or with `{"library"}`), Sunlight writes `steamapps/appmanifest_<appid>.acf` in that library: `StateFlags` 1026 (update required, update started), the app's `installdir` from `appinfo.vdf`, `LastOwner` the current account. It never overwrites a manifest.
3. It restarts the Steam client (`--steam-restart-cmd`, default `steam -shutdown` and wait for it to come back, else `steam -silent`), a few seconds after the last install request so several installs share one restart. A running client ignores a manifest written next to it (and `steam://install` would open the dialog); at start it loads the stub and resumes it as an interrupted update, in that library, without a dialog. Dependencies (Steam Linux Runtime, for example) are installed first, in the same library.
4. The restart waits while a game session runs, a launch is queued, a Steam game is running (a `reaper SteamLaunch` process on Linux, `RunningAppID` on Windows) or a Moonlight client streams from Sunshine, also a stream Sunlight did not start. Sunshine binds its video, control and audio UDP ports (`port` + 9, 10, 11: 47998-48000 by default) only while a stream runs, and an RTSP connection on `port` + 21 is a stream starting; Sunlight reads the socket tables (`/proc/net`, `GetExtendedUdpTable` / `GetExtendedTcpTable`), trusted when Sunshine's TCP listeners are visible (same network namespace). Otherwise it reads Sunshine's log (`log_path`, default `sunshine.log`): `New streaming session started [active sessions: N]` / `CLIENT CONNECTED` against `CLIENT DISCONNECTED` / `Ping Timeout`. When neither can be read, it assumes a stream. Meanwhile the download stays `install_requested` with a `hint` saying why, and does not expire.
5. The download stays `install_requested` until the client rewrites the stub; from then on the manifest drives the state as for any install. If the client never takes the stub over (15 minutes after the restart), Sunlight deletes it and sends `install.expired`; cancelling before that deletes it too. If the client installs elsewhere (from its own dialog), its manifest wins and the stub is deleted.

Verified on steam-headless (2026-11-29, Hollow Knight: Silksong, 2.27 GB download, 8.2 GB on disk): with the client running, the stub was ignored and `steam://install` opened the dialog; after one client restart, `content_log.txt` showed `Loaded 1 apps from install folder "/mnt/games/GameLibrary/Steam/steamapps"`, the two runtimes then the game downloaded into that library (77 s for the game), `StateFlags` 1026 then 4, and no dialog. Second check with Sunlight's own restart (Baba Is You, 88 MB download): install request at 21:03:35, `steam -shutdown` 5 s later, the client back 14 s after that (the unit's supervisor restarted it, `NRestarts` 1, unit active), the stub loaded 33 s after the restart, then Steam Linux Runtime 3.0 (sniper) as a dependency and the game, with live bytes, speed and ETA, installed at 21:05:27; no dialog.

### Uninstalling without Steam's dialog

`steam://uninstall/<appid>` always opens a confirmation dialog on the PC, for an installed game as for a download being cancelled. Seen on Mewenn (2026-11-30): a download cancelled from the iPhone waited for that click; Sunlight sent `install.attention` after 30 s, but nobody was at the PC and the cancel never happened.

With `--steam-uninstall restart` (the default `auto` picks it with `--steam-library-install manifest`, since client restarts are then accepted anyway), Sunlight does not open the URI:

1. The uninstall (or cancel) is recorded and the download shows `uninstalling` with a `hint`: Steam restarts to remove the game, as soon as no game or stream runs (and why it waits), then "Restarting Steam to remove the game.". `uninstall.requested` is sent for an uninstall, as before.
2. It shares the client restart of the installs into a library, with the same rules: a few seconds after the last request, and never while a game session runs, a launch is queued, a Steam game runs or a Moonlight client streams.
3. Once the old client has exited, and before it starts again, Sunlight deletes `appmanifest_<appid>.acf` and `workshop/appworkshop_<appid>.acf`, then moves `common/<installdir>`, `downloading/<appid>`, `temp/<appid>`, `shadercache/<appid>` and `workshop/content/<appid>` to a `.sunlight-removed-*` folder of the library, deleted in the background. A stopped client keeps no other state about the app: it starts without the game. The install folder is kept when another app of the library uses the same `installdir`. `compatdata/<appid>` (the Proton prefix, where many games keep their saves) is kept, so saves that are not in Steam Cloud survive.
4. The manifest is gone: `uninstall.finished`, or `install.cancelled` for a cancel. An install of that game is refused with `409 busy` until then. If the client does not restart (the restart fails, or a `--steam-restart-cmd` is set, which gives no point where the client is down), nothing is removed and the request is dropped with a warning in the log.

## What still needs a real PC

- `steam steam://install/<appid>` through the agent on steam-headless: the init.d location, the user the script runs as, `DISPLAY`.
- Whether the install and uninstall dialogs appear, their window titles, and a working `--confirm-cmd`.
- Cancel with `--steam-uninstall dialog`: `steam://uninstall/<appid>` on a game that is downloading, queued or paused stops the download and removes the partial files after Steam's confirmation (the API reports `uninstalling` until the manifest disappears). The `restart` mode is tested against fake libraries; its first run on steam-headless is still to watch. Steam has no documented URI to pause, resume or update a download, so the Steam provider does not advertise `pause` nor `update`; `install_library` needs `--steam-library-install manifest`.
- `--steam-library-install manifest` on Windows: the restart, `RunningAppID` and the socket tables are untested. (Linux verified on steam-headless, 2026-11-29: Sunlight's own `steam -shutdown`, the supervisor restart, live progress and dependencies, see [Installing into a chosen library](#installing-into-a-chosen-library).)
- `pipe` mode: does the client accept a bare `steam://...` line on `~/.steam/steam.pipe`?
- How often Steam rewrites the appmanifest during a download (it decides how smooth the progress is), and the `StateFlags` values seen during download, pause, update and uninstall.
- `appinfo.vdf` parsing on a client still using the single file (v29 format, tested on synthetic files only). The sharded cache (`appcache/appinfo/`, v2A) was checked against a real client in December 2026.
- mDNS visibility from an iPhone with host networking (could not be checked from the dev machine). On TrueNAS, IPv4 discovery needs the D-Bus mount described in [mDNS](#mdns).
- Windows: registry detection, `steam.exe steam://...`, disk space on several drives.
- Artwork URLs for recent games, which may only exist under the newer `store_item_assets` paths.
- Launching: the steam-headless Sunshine runs `/run/sunlight/sunlight launch` as the `default` user and reaches `/run/sunlight/control.sock`; `steam steam://rungameid/<appid>` and `steam -applaunch <appid> <args>` reach the running client; current Steam still starts games under `reaper SteamLaunch AppId=<appid>`; the time Proton games take to appear (3 minute limit).
- Sunshine: SIGTERM to the runner when the user quits the app, `exit-timeout`, and the undo command after a natural exit.
- Game ready: verified on Mewenn (steam-headless, KWin, rootless Xwayland `:0`, streams from Moonlight) on 2026-11-30: the runner reaches `DISPLAY=:0` without `XAUTHORITY`; Silksong (native Unity, through Steam) is seen by `_NET_WM_PID` in the reaper tree and ready as `fullscreen` 36 s after the launch; an image probe cropped from a 1280×720 frame matched the 1920×1080 stream at 0.987 (reason `image`, 39 s); Longshot (Ocarina of Time) draws a native Wayland window, invisible to window probes (`timeout`), and is ready through its log (reason `log`, 49 s, right after its shader start-up). Still untested: a Proton game (none installed there), the window title of Big Picture (shortcuts are not launched on Mewenn), the web UI grab from the server process, and on Windows the detection and GDI capture (`EnumWindows`, foreground, monitor rect, `BitBlt`).
- Steam collections: the current format of `cloud-storage-namespace-1.json` (tested on samples), and how fast the client writes it after a change.
- Windows: the logon task (`schtasks`), the console closing with `--hide-console` and logs in `sunlight.log`; systemd user unit and linger on a desktop Linux.
- Web UI: on a phone and through the self-signed certificate warning of each browser.
- Windows: the `Apps\<appid>\Running` registry value, games whose executable lives outside the install folder, `taskkill` closing games cleanly, AF_UNIX control socket between Sunshine and the server.

## Layout

```
cmd/sunlight          CLI: serve, agent, launch, stop, service, web, mcp, pair, clients
internal/vdf          text and binary KeyValues parsers
internal/provider     Provider interface, capabilities, model, registry, launch plans, Sunshine env, filters and facets
internal/steam        Steam provider: libraries, manifests, owned games, appinfo, launchers, tracker, launch plans, store metadata, categories and tags
internal/custom       declarative providers: definitions, folder scan, manual games, Steam shortcut artwork, manager
internal/lichii       Lichii provider type: detection, defaults, play time, status
internal/shortcuts    built-in "system" provider: desktop and Steam Big Picture shortcuts
internal/prompt       questions providers ask during an operation: prompts, answers, expiry, events
internal/mcp          MCP server (JSON-RPC, Streamable HTTP) and its tools
internal/session      launch/stop: session manager, control socket, runner, process finders, ready probes (game ready)
internal/display      the PC's display: windows of the game's processes and screen captures (X11, Windows)
internal/imgmatch     low resolution grayscale image matching for image probes
internal/ready        reference images of image probes, templates in launch plans, probe tests from the web UI
internal/activity     play history of the sessions (activity.json)
internal/marks        favorite and hidden marks (marks.json)
internal/overrides    SteamGridDB/IGDB games, artwork and ready detection chosen per game (overrides.json)
internal/artwork      SteamGridDB client and cached resolver
internal/metadata     metadata for non-Steam games: Steam store and IGDB sources, strict name matching, cached resolver
internal/settings     service keys editable from the web UI (settings.json)
internal/cache        JSON file cache for web services
internal/api          HTTP handlers, SSE, LAN filter, admin API, web UI endpoints
internal/web          web UI password and sessions, MCP tokens, embedded static UI (static/)
internal/logbuf       in-memory log ring for the Logs page
internal/auth         pairing and tokens
internal/tlscert      self-signed certificate
internal/agent        sidecar <-> agent protocol
internal/mdns         _moonshine._tcp advertisement
internal/events       pub/sub for SSE
internal/service      signals / Windows service
internal/sysinfo      disk usage
deploy/               docker-compose example, steam-headless init script, Sunshine apps example
```
