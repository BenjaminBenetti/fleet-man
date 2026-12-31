# Cinnamon 6.6's keyboard settings need a bus connection even if localed
# isn't running in this container.
if [ ! -S /run/dbus/system_bus_socket ] && [ -z "${DBUS_SYSTEM_BUS_ADDRESS:-}" ]; then
    export DBUS_SYSTEM_BUS_ADDRESS="$DBUS_SESSION_BUS_ADDRESS"
fi

# With software GLX, resizing the Xvnc framebuffer can crash Cinnamon's
# compositor in Mesa's swrast driver (Debian 13). Cogl's GLES backend uses
# EGL and handles repeated resizes. Keep explicit drivers and GPU defaults.
if [ -z "${FLEET_DESKTOP_RENDER_NODE:-}" ] && [ -z "${COGL_DRIVER:-}" ]; then
    export COGL_DRIVER=gles2
fi

# Keep an idle desktop usable when the container user has no login
# password. These settings live in this session's private XDG profile.
if command -v gsettings >/dev/null 2>&1; then
    gsettings set org.cinnamon.desktop.session idle-delay 0
    gsettings set org.cinnamon.desktop.screensaver lock-enabled false
fi

# Debian's Adwaita theme no longer ships the default timed wallpaper.
schema=org.cinnamon.desktop.background
if [ ! -f /usr/share/themes/Adwaita/backgrounds/adwaita-timed.xml ] &&
   command -v gsettings >/dev/null 2>&1 &&
   gsettings get "$schema" picture-uri | grep -q adwaita-timed.xml; then
    for wallpaper in /usr/share/backgrounds/gnome/adwaita-l.jpg /usr/share/images/desktop-base/desktop-background; do
        if [ -f "$wallpaper" ]; then
            gsettings set "$schema" picture-uri "file://$wallpaper"
            break
        fi
    done
fi
exec cinnamon-session --session cinnamon
