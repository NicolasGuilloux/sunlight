#!/usr/bin/env bash
# steam-headless user init script: runs `sunlight agent` next to the Steam
# client so the Sunlight sidecar can deliver steam://install|uninstall URIs.
#
# The sidecar copies its own binary to /run/sunlight/sunlight at startup
# (SUNLIGHT_EXPORT_BINARY), so both sides always run the same version.
#
# TO VERIFY on a real steam-headless: the init.d location and whether the
# script runs as root or as the "default" user. The agent must run as the
# Steam user with the desktop DISPLAY so that `steam steam://...` reaches the
# running client and xdotool can see its windows.

set -u
RUN_DIR=/run/sunlight
BIN="$RUN_DIR/sunlight"
STEAM_USER="${USER:-default}"
export DISPLAY="${DISPLAY:-:55}"

# Optional: accept Steam's install/uninstall dialog automatically (needs
# xdotool in the image). Window titles depend on the Steam UI, check them
# with `xdotool search --name .` while the dialog is open.
CONFIRM_CMD="${SUNLIGHT_CONFIRM_CMD:-}"
# Example:
# CONFIRM_CMD='xdotool search --sync --onlyvisible --name "^Install" windowactivate --sync key Return'

(
  for _ in $(seq 1 120); do [ -x "$BIN" ] && break; sleep 1; done
  if [ ! -x "$BIN" ]; then echo "sunlight-agent: $BIN not found (is the sidecar running?)" >&2; exit 0; fi
  cmd=("$BIN" agent --agent-socket "$RUN_DIR/agent.sock" --confirm-cmd "$CONFIRM_CMD")
  if [ "$(id -u)" = "0" ]; then
    exec su "$STEAM_USER" -s /bin/bash -c "DISPLAY=$DISPLAY $(printf '%q ' "${cmd[@]}")"
  else
    exec "${cmd[@]}"
  fi
) >>/tmp/sunlight-agent.log 2>&1 &
