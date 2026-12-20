print_header "Configure Sunlight"

# mDNS relay to the host's avahi (sunlight-avahi-relay): Sunlight's start
# script uses it when @relayDir@ exists. Decided again at every start.
relay_ini=/etc/supervisor.d/sunlight-avahi-relay.ini
rm -rf @relayDir@
[ -f "${relay_ini:?}" ] && sed -i 's|^autostart.*=.*$|autostart=false|' "${relay_ini:?}"

if [ "${ENABLE_SUNLIGHT:-}" = "true" ] && [ "${MODE}" != "s" ] && [ "${MODE}" != "secondary" ]; then
    print_step_header "Enable Sunlight service"
    sed -i 's|^autostart.*=.*$|autostart=true|' /etc/supervisor.d/sunlight.ini

    if [ -f "${relay_ini:?}" ] && [ -S @hostBus@ ]; then
        if timeout 10 @dbusSend@ --bus=unix:path=@hostBus@ --print-reply --reply-timeout=5000 \
            --dest=org.freedesktop.DBus / org.freedesktop.DBus.NameHasOwner string:org.freedesktop.Avahi 2>/dev/null |
            grep -q 'boolean true'; then
            print_step_header "Enable the relay to the host's avahi (mDNS)"
            mkdir -p -m 0755 @relayDir@
            sed -i 's|^autostart.*=.*$|autostart=true|' "${relay_ini:?}"
        else
            print_step_header "No avahi on the host's D-Bus (@hostBus@): Sunlight answers mDNS itself"
        fi
    fi

    # Homes created before Sunlight was enabled: add its app to Sunshine's
    # apps (new homes get it from /templates/sunshine/apps.json). An app of
    # the same name is left as it is.
    apps_json="${USER_HOME:?}/.config/sunshine/apps.json"
    app_json=/templates/sunlight/sunshine-app.json
    app_name="$(jq -r .name "${app_json:?}")"
    if [ -f "${apps_json:?}" ] && ! jq -e --arg name "${app_name:?}" 'any(.apps[]?; .name == $name)' "${apps_json:?}" >/dev/null 2>&1; then
        if jq --slurpfile app "${app_json:?}" '.apps += $app' "${apps_json:?}" >"${apps_json:?}.sunlight-tmp"; then
            print_step_header "Add the '${app_name:?}' app to Sunshine (previous file: apps.json.bak-sunlight)"
            cp -p "${apps_json:?}" "${apps_json:?}.bak-sunlight"
            # Rewrite in place: the file keeps its owner
            cat "${apps_json:?}.sunlight-tmp" >"${apps_json:?}"
        else
            print_step_header "Could not read ${apps_json:?}: add the '${app_name:?}' app from Sunlight's web UI"
        fi
        rm -f "${apps_json:?}.sunlight-tmp"
    fi
else
    print_step_header "Disable Sunlight service"
fi

echo -e "\e[34mDONE\e[0m"
