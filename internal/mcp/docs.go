package mcp

const instructions = `Sunlight runs on a gaming PC next to Sunshine (game streaming). It gathers games from providers (Steam, emulators, games added by hand) for the Moonshine app and a web UI.

Games start through Sunshine: launch_game queues a game, then the user starts a stream of the generic Sunshine app ("Sunlight") from Moonlight or Moonshine; that app's command starts the queued game fullscreen and stops it when the stream ends. Commands therefore run on the gaming PC, as the user Sunlight runs as.

Adding games:
- One game: save_game with a name and a command (provider "custom", the games added by hand).
- A whole emulator or folder of games: write a custom provider. Use list_files to find the emulator executable and the game folders, read provider_format, check the result with preview_provider (it shows the games found and the expanded commands), then save_provider.
- Lichii (Switch emulator) has its own type: {"id": "lichii", "type": "lichii"} gets every default; only override what differs (scan folders...).

Prefer fullscreen flags in emulator commands, and avoid commands that fork into the background and exit at once: the session lasts as long as the command runs.`

const formatDoc = `A custom provider definition (JSON object). Saved in <data-dir>/providers/<id>.json.

Provider fields:
- id (required): 1-32 lowercase letters, digits and dashes. Used in URLs. "steam" is reserved; "custom" is the provider of games added by hand.
- name (required): display name.
- type: "" for a plain definition, or a known program ("lichii") whose defaults fill the empty fields. See "types".
- description: free text.
- disabled: true keeps the definition but lists no game.
- executable: the program the games run with (an emulator), referenced as {exe} in commands.
- command: how to start a game. Placeholders:
    {exe} executable, {path} game file (absolute), {file} its name, {stem} its name without extension, {dir} its folder,
    {name} game name, {id} game id, {platform} platform,
    and from the Sunshine stream: {width} {height} {fps} {hdr} (0/1) {resolution} (WxH).
  Without "shell", the command is split into arguments like a shell would (quotes group words) but runs without a shell:
  a placeholder value never splits an argument, so paths with spaces are safe. An argument whose placeholder has no value
  is dropped, together with a "-flag" just before it ("-w {width}" disappears outside a stream).
- shell: true runs the command with "sh -c" (cmd /C on Windows); placeholder values are quoted for you. Use it for pipes, "&&", variables.
- working_dir: folder the command runs in.
- env: extra environment variables, {"NAME": "value"}. Sunshine's SUNSHINE_* variables are always passed.
- platform: system of the games ("ps2", "snes"...).
- categories, tags: labels added to every game (categories: what the game is, e.g. a platform or genre; tags: finer labels).
- scan: folders searched for game files, each:
    path (required, absolute), extensions (required, e.g. [".iso", ".chd"]), label (added to the categories, e.g. "PS2"),
    platform, categories, tags, recursive (default true), exclude (regular expression on file names),
    skip_updates (drop update/DLC files: "[v65536]", "Update", "DLC"), clean_names (strip release tags:
    "Metroid Dread V2.1.0 Eur SuperXCi - CLC.xci" -> "Metroid Dread"; otherwise the name is the file name without extension).
  Game ids come from the names ("metroid-dread"), made unique with the label when two folders hold the same game.
- games: games listed by hand, each:
    name (required), id (default: from the name), path (game file, for {path}), command (overrides the provider command),
    shell, working_dir, env, platform, categories, tags, description, developers, publishers, release_date,
    steam_appid (exact SteamGridDB artwork match, and Steam store metadata, when the game exists on Steam),
    igdb_id (the IGDB game to take the metadata from, when the name search picks the wrong one or none),
    steamgriddb_id (the SteamGridDB game to take the artwork from, the id in its steamgriddb.com/game/... URL),
    artwork: {portrait (2:3 cover), portrait_clean (2:3 cover without the logo or title), hero (wide background), logo (transparent), header (wide 460x215), icon}: http(s) URLs or absolute file paths,
    ready (replaces the provider's ready detection for this game, see "ready").
  An entry whose id is the id of a scanned game completes that game (better name, artwork, tags...).
- hidden: game ids not to list.
- steam_shortcut_art: true reuses the artwork of a Steam shortcut (added by Steam ROM Manager) whose command mentions the game file.
- ready: when a launched game counts as on screen (event game.ready; Moonshine shows a loading screen until then). Default: a full
  screen window of the game. Object: {"match": "any"|"all" (default any), "timeout_seconds": n (detection gives up, reason "timeout";
  default: the server's, 120 s), "debounce_ms": n (750: fullscreen, window and image probes must hold that long), "probes": [...]}.
  Probes (each {"type": ...}):
    {"type": "fullscreen", "title": "regex", "owner": "game"|"any"}: a window of the game covers the display (owner "any": any window whose title matches);
    {"type": "window", "title": "regex", "owner": ...}: a window of the game is visible (at least 160x120), optionally with a matching title;
    {"type": "image", "image": "<name in data-dir/ready or absolute path>", "region": {"x","y","w","h"} (fractions 0-1), "threshold": 0.9}:
      the region looks like the reference image (a crop of a screenshot of the ready screen; easiest made in the web UI, Ready page of a game);
    {"type": "log", "path": "~/.config/emu/log.txt", "pattern": "regex"}: a line written after the launch matches;
    {"type": "command", "command": "...", "shell": false}: a command exits with 0 (SUNLIGHT_PIDS, SUNLIGHT_GAME_ID in its environment).
  Every probe takes "interval_ms". Per game, set_ready overrides it for any provider (Steam included).

Artwork: without explicit artwork, SteamGridDB is searched by name when Sunlight has a SteamGridDB key.
Metadata: games of custom providers are completed automatically (description, developers, publishers, release date,
screenshots, genres as categories, game modes as tags): from the Steam store when the name matches a Steam game exactly
(or steam_appid is set), and from IGDB for every platform when IGDB credentials are set (set_service_keys). Values typed in
an entry (description, developers...) always win. Names are matched strictly: set igdb_id or steam_appid when a game is not found.`

var examples = []map[string]any{
	{
		"title": "A game added by hand (provider \"custom\", use save_game)",
		"game": map[string]any{
			"name":       "Celeste",
			"command":    "/home/user/Games/Celeste/Celeste",
			"categories": []string{"Platformer"},
			"tags":       []string{"Indie"},
			"artwork":    map[string]any{"portrait": "/home/user/Pictures/celeste-cover.png"},
		},
	},
	{
		"title": "An emulator scanning a ROM folder",
		"definition": map[string]any{
			"id":         "pcsx2",
			"name":       "PlayStation 2",
			"executable": "/home/user/Applications/pcsx2-Qt.AppImage",
			"command":    "{exe} -fullscreen -nogui -batch -- {path}",
			"platform":   "ps2",
			"scan": []map[string]any{{
				"path":        "/mnt/library/Emulation/roms/ps2",
				"extensions":  []string{".iso", ".chd", ".cso"},
				"label":       "PS2",
				"clean_names": true,
			}},
		},
	},
	{
		"title": "RetroArch with one core per folder (shell command)",
		"definition": map[string]any{
			"id":      "retroarch",
			"name":    "RetroArch",
			"command": "retroarch -f -L ~/.config/retroarch/cores/{platform}_libretro.so {path}",
			"shell":   true,
			"scan": []map[string]any{
				{"path": "/mnt/roms/snes", "extensions": []string{".sfc", ".smc"}, "label": "SNES", "platform": "snes9x"},
				{"path": "/mnt/roms/gba", "extensions": []string{".gba"}, "label": "GBA", "platform": "mgba"},
			},
		},
	},
	{
		"title": "Lichii with explicit folders, one game hidden and another one renamed",
		"definition": map[string]any{
			"id":   "lichii",
			"type": "lichii",
			"name": "Lichii",
			"scan": []map[string]any{
				{"path": "/mnt/library/Emulation/roms/switch", "label": "Switch"},
				{"path": "/mnt/library/Emulation/roms/switch2", "label": "Switch 2"},
			},
			"hidden": []string{"just-dance-2023"},
			"games":  []map[string]any{{"id": "cadence-of-hyrule", "name": "Cadence of Hyrule"}},
		},
	},
}
