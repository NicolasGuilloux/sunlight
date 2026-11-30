#!/bin/sh
# Remove the notifications that show over a game in the stream (steam-headless, Plasma 6).
# Usage: stream-notifs.sh apply|rollback [kde|steam|steam-restart]   (kde + steam-restart by default)
#
# kde:   plasmaparc [General] DefaultOutputDeviceOsd=false. plasma-pa's kded module
#        (audioshortcutsservice) shows the speaker OSD when the default output changes,
#        e.g. when Sunshine creates sink-sunshine-stereo at stream start. The module is
#        reloaded so it reads the setting. Volume, mute and microphone OSDs are untouched.
# steam: in the user's localconfig.vdf, section "system" (Steam client settings):
#        ControllerConnectNotificationToast=0 (Settings > Notifications, "When I connect or
#        disconnect a controller": no "Controller connected" toast), and
#        EnableSCTenFootOverlayCheckNew=1 (Settings > In Game, "Use the Big Picture Overlay
#        when using a controller"): with a controller connected the in-game overlay is the
#        gamepad one, which does not queue the "Access Steam features" splash toast of the
#        desktop overlay. The overlay itself stays enabled (Guide button).
#        Steam rewrites the file while it runs: the steam part refuses to run unless the
#        client is stopped.
# steam-restart: the steam part through a clean client restart. Refuses unless Sunshine is
#        free (no stream). Sends steam -shutdown (as steam-headless' own stop helper does),
#        waits for the client to exit, then edits the file. The unit's supervisor
#        (Restart=always, RestartSec=5) starts the client again. The steam-headless user may
#        not run systemctl stop on that unit, only restart and start.
#
# Backups: ~/.config/plasmaparc.bak-notifs-20261130[.absent], localconfig.vdf.bak-notifs-20261130,
# and the previous values of the two Steam keys in localconfig.vdf.notifs-20261130.prev.json
# (rollback restores only those keys, not the whole file, which Steam keeps updating).
set -e
B=bak-notifs-20261130
C=$HOME/.config
ACTION=$1
PART=${2:-all}

kded() {
  busctl --user call org.kde.kded6 /kded org.kde.kded6 unloadModule s audioshortcutsservice >/dev/null || true
  busctl --user call org.kde.kded6 /kded org.kde.kded6 loadModule s audioshortcutsservice >/dev/null || true
}

kde() {
  case "$ACTION" in
  apply)
    if [ -e "$C/plasmaparc" ]; then [ -e "$C/plasmaparc.$B" ] || cp -p "$C/plasmaparc" "$C/plasmaparc.$B"
    else [ -e "$C/plasmaparc.$B" ] || : > "$C/plasmaparc.$B.absent"; fi
    kwriteconfig6 --notify --file plasmaparc --group General --key DefaultOutputDeviceOsd false
    ;;
  rollback)
    if [ -e "$C/plasmaparc.$B.absent" ]; then rm -f "$C/plasmaparc" "$C/plasmaparc.$B.absent"
    elif [ -e "$C/plasmaparc.$B" ]; then cp -p "$C/plasmaparc.$B" "$C/plasmaparc"; fi
    ;;
  esac
  kded
  echo "kde $ACTION done"
}

steam_cfg() {
  if pgrep -u "$(id -u)" -x steam >/dev/null; then
    echo "steam: the client is running; stop it first, or use the steam-restart part" >&2
    exit 3
  fi
  for cfg in "$HOME"/.local/share/Steam/userdata/*/config/localconfig.vdf; do
    [ -e "$cfg.$B" ] || [ "$ACTION" != apply ] || cp -p "$cfg" "$cfg.$B"
    python3 - "$ACTION" "$cfg" <<'EOF'
import json, os, re, shutil, sys
action, path = sys.argv[1], sys.argv[2]
want = {"ControllerConnectNotificationToast": "0", "EnableSCTenFootOverlayCheckNew": "1"}
prev_path = path + ".notifs-20261130.prev.json"
lines = open(path, encoding="utf-8").read().split("\n")
# the "system" section at depth 1: \t"system" then \t{ ... \t}
try:
    start = next(i for i, l in enumerate(lines) if l == '\t"system"' and lines[i + 1] == "\t{")
except StopIteration:
    end = len(lines) - 1
    while lines[end] != "}":
        end -= 1
    lines[end:end] = ['\t"system"', "\t{", "\t}"]
    start = end
end = next(i for i in range(start + 2, len(lines)) if lines[i] == "\t}")
def find(key):
    for i in range(start + 2, end):
        m = re.match(r'^\t\t"([^"]+)"\t\t"([^"]*)"$', lines[i])
        if m and m.group(1) == key:
            return i, m.group(2)
    return None, None
if action == "apply":
    if not os.path.exists(prev_path):
        json.dump({k: find(k)[1] for k in want}, open(prev_path, "w"))
    target = want
else:
    if not os.path.exists(prev_path):
        print("steam: nothing to roll back in", path); sys.exit(0)
    target = json.load(open(prev_path))
for key, val in target.items():
    i, _ = find(key)
    if val is None:
        if i is not None:
            del lines[i]; end -= 1
    elif i is not None:
        lines[i] = '\t\t"%s"\t\t"%s"' % (key, val)
    else:
        lines.insert(end, '\t\t"%s"\t\t"%s"' % (key, val)); end += 1
open(path + ".tmp", "w", encoding="utf-8").write("\n".join(lines))
shutil.copymode(path, path + ".tmp")
os.replace(path + ".tmp", path)
if action == "rollback":
    os.remove(prev_path)
print("steam", action, "done:", path)
EOF
  done
}

steam_restart() {
  curl -s http://127.0.0.1:47989/serverinfo | grep -q SUNSHINE_SERVER_FREE || {
    echo "steam-restart: Sunshine is not free (stream or game running); not restarting Steam" >&2; exit 4; }
  if pgrep -u "$(id -u)" -x steam >/dev/null; then
    set -a
    [ -r /run/steam-headless/session-environment ] && . /run/steam-headless/session-environment
    set +a
    timeout --kill-after=1 5 /usr/bin/steam -steamos3 -shutdown >/dev/null 2>&1 || true
    i=0
    while pgrep -u "$(id -u)" -x steam >/dev/null || pgrep -u "$(id -u)" -x steamwebhelper >/dev/null; do
      i=$((i + 1))
      [ $i -le 300 ] || { echo "steam-restart: the client did not exit in 30 s; nothing changed" >&2; exit 5; }
      sleep 0.1
    done
  fi
  steam_cfg
  echo "steam-restart: the unit starts the client again in a few seconds"
}

USAGE="usage: $0 apply|rollback [kde|steam|steam-restart]"
case "$ACTION" in apply|rollback) ;; *) echo "$USAGE" >&2; exit 2 ;; esac
case "$PART" in
kde) kde ;;
steam) steam_cfg ;;
steam-restart) steam_restart ;;
all) kde; steam_restart ;;
*) echo "$USAGE" >&2; exit 2 ;;
esac
