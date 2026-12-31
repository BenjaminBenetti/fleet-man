#!/bin/sh
# The supervisor runs this inside a private D-Bus session and reaps all
# descendants together on failure, logout or explicit termination.
set -eu
umask 077
exec 3<&0 </dev/null
: "${XDG_RUNTIME_DIR:?}" "${XDG_CONFIG_HOME:?}" "${DISPLAY:?}" "${DBUS_SESSION_BUS_ADDRESS:?}"
export XDG_SESSION_TYPE=wayland
# Some shells need a bus connection even in an instance with no system
# bus. Resolve those requests on the unprivileged session's private bus.
if [ ! -S /run/dbus/system_bus_socket ]; then
    export DBUS_SYSTEM_BUS_ADDRESS="$DBUS_SESSION_BUS_ADDRESS"
fi

fail() { echo "Fleet desktop: $*" >&2; exit 1; }
running() { kill -0 "$1" 2>/dev/null || fail "$2 exited during startup"; }

# Let the compositor release its Xwayland sockets before the supervisor
# tears down D-Bus and the outer X display. Only use our own child's PID.
listen_for_stop() {
    if read -r action && [ "$action" = stop ]; then
        if [ "$session" = hyprland ]; then
            # KWin exits with the session it launched.
            hyprctl -i 0 dispatch "$hypr_exit" || kill -TERM "$desktop"
        else
            : > "$XDG_RUNTIME_DIR/fleet-desktop-stopping"
            kill -TERM "$desktop"
        fi
    fi
}

# The supervisor bounds startup. Also stop as soon as the shell dies, so
# users see the error from the compositor instead of a timeout.
await_service() {
    while ! gdbus wait --session --timeout 1 "$1"; do
        running "$desktop" "$1"
    done
}

# Xvnc is the outer display. The nested compositor is the only large
# top-level window there. xdotool's name search misses KWin and Mutter,
# which set only _NET_WM_NAME. Wait until X can actually focus the window.
await_window() {
    while :; do
        preview=$(LC_ALL=C xwininfo -root -children | awk '
            $1 ~ /^0x/ && $(NF-1) ~ /^[0-9]+x[0-9]+[+-]/ {
                split($(NF-1), size, /[x+-]/)
                if (size[1] > 350 && size[2] > 250) {print $1; exit}
            }')
        if [ -n "$preview" ] && LC_ALL=C xwininfo -id "$preview" | grep -q 'Map State: IsViewable'; then
            return
        fi
        running "$desktop" "Compositor"
        [ -z "$viewer" ] || running "$viewer" "Mutter viewer"
        sleep 0.1
    done
}

# KWin is the parent for Hyprland. Its only app should fill the entire
# output without decorations or intercepting Hyprland's own shortcuts.
hyprland_config() {
    cat >"$XDG_CONFIG_HOME/kwinrulesrc" <<'RULES'
[General]
count=1
rules=1
[1]
Description=Hyprland
wmclass=.*
wmclassmatch=3
types=1
fullscreen=true
fullscreenrule=2
noborder=true
noborderrule=2
RULES
    # The distribution's example config usually assumes a launcher and
    # terminal that aren't installed. Give each session usable defaults.
    mkdir -p "$XDG_CONFIG_HOME/hypr"
    if [ -f /usr/share/hypr/hyprland.lua ] || Hyprland --version 2>/dev/null | grep -Eq 'Hyprland v?(0\.(5[5-9]|[6-9][0-9])\.|[1-9])'; then
        hypr_exit='hl.dsp.exit()'
        cat >"$XDG_CONFIG_HOME/hypr/hyprland.lua" <<'LUA'
hl.monitor({output="", mode="preferred", position="auto", scale=1})
hl.config({ecosystem={no_update_news=true, no_donation_nag=true}})
hl.bind("SUPER + Return", hl.dsp.exec_cmd("foot"))
hl.bind("ALT + Return", hl.dsp.exec_cmd("foot"))
hl.bind("SUPER + R", hl.dsp.exec_cmd("wofi --show drun"))
hl.bind("ALT + F2", hl.dsp.exec_cmd("wofi --show drun"))
hl.bind("SUPER + Q", hl.dsp.window.close())
hl.bind("ALT + F4", hl.dsp.window.close())
for i = 1, 9 do
    hl.bind("SUPER + " .. i, hl.dsp.focus({workspace=i}))
    hl.bind("SUPER + SHIFT + " .. i, hl.dsp.window.move({workspace=i}))
end
hl.on("hyprland.start", function() hl.exec_cmd("foot") end)
LUA
    else
        # Hyprland through 0.54 uses hyprlang.
        hypr_exit='exit'
        cat >"$XDG_CONFIG_HOME/hypr/hyprland.conf" <<'HYPR'
monitor=,preferred,auto,1
exec-once=foot
bind=SUPER,RETURN,exec,foot
bind=ALT,RETURN,exec,foot
bind=SUPER,R,exec,wofi --show drun
bind=ALT,F2,exec,wofi --show drun
bind=SUPER,Q,killactive,
bind=ALT,F4,killactive,
HYPR
        for i in 1 2 3 4 5 6 7 8 9; do
            printf 'bind=SUPER,%s,workspace,%s\nbind=SUPER SHIFT,%s,movetoworkspace,%s\n' "$i" "$i" "$i" "$i"
        done >>"$XDG_CONFIG_HOME/hypr/hyprland.conf"
    fi
}

viewer_mode=
viewer=
session=$1
case "$session" in
gnome)
    export XDG_CURRENT_DESKTOP=GNOME
    # This private profile should stay usable on reconnect. Instance
    # accounts often have no password to unlock an idle session.
    gsettings set org.gnome.desktop.session idle-delay 0 || :
    gsettings set org.gnome.desktop.screensaver lock-enabled false || :
    # The standard favorites often point only to missing applications.
    terminal=xterm.desktop
    [ ! -f /usr/share/applications/debian-xterm.desktop ] || terminal=debian-xterm.desktop
    gsettings set org.gnome.shell favorite-apps "['$terminal', 'org.gnome.Nautilus.desktop']" || :
    shell_options=$(gnome-shell --help 2>&1)
    case "$shell_options" in
    *--x11*)
        # Mutter's old nested backend only reads its dummy monitor size
        # once. Its X11 backend follows Xvnc's RandR changes directly.
        export XDG_SESSION_TYPE=x11
        set -- --x11
        case "$shell_options" in *--sm-disable*) set -- "$@" --sm-disable;; esac
        gnome-shell "$@" 3<&- &
        desktop=$!
        ;;
    *)
        # GNOME 49+ uses PipeWire for the headless shell's virtual monitor.
        # Start the viewer separately on the *outer* display. Launching it
        # via --devkit can inherit the inner Xwayland cookie or even connect
        # back into the new Wayland session itself.
        # The pointer-lock helper needs this session's private Mutter bus.
        printf '%s' "$DBUS_SESSION_BUS_ADDRESS" > "$XDG_RUNTIME_DIR/fleet-gnome-bus"
        case "$(LC_ALL=C gnome-shell --version)" in
        *' 49.'*) viewer_mode=gnome49;;
        *)
            viewer_mode=devkit
            devkit=$(command -v mutter-devkit || command -v /usr/libexec/mutter-devkit || command -v /usr/lib/mutter-devkit) || fail "Mutter devkit is missing"
            ;;
        esac
        pipewire 3<&- &
        pipe=$!
        while [ ! -S "$XDG_RUNTIME_DIR/pipewire-0" ]; do
            running "$pipe" "PipeWire"
            sleep 0.1
        done
        wireplumber 3<&- &
        # Ask Mutter for the separate Xwayland display range starting at
        # :1024. In the default range it reads Hyprland's zero-padded lock
        # PIDs as octal and can replace a live session's X11 sockets.
        RUNNING_UNDER_GDM=1 gnome-shell --wayland --headless 3<&- &
        desktop=$!
        ;;
    esac
    ;;
kde|hyprland)
    geometry=$(xdotool getdisplaygeometry)
    width=${geometry% *} height=${geometry#* }
    export QT_FORCE_STDERR_LOGGING=1
    kwin=$(command -v kwin_wayland) || fail "KWin Wayland is missing"
    if ! "$kwin" --help >/dev/null 2>&1; then
        # KWin can be packaged with CAP_SYS_NICE, which prevents exec in
        # ordinary containers. A private copy runs without capabilities.
        cp "$kwin" "$XDG_RUNTIME_DIR/kwin_wayland"
        kwin="$XDG_RUNTIME_DIR/kwin_wayland"
    fi
    if [ "$session" = kde ]; then
        export XDG_CURRENT_DESKTOP=KDE KDE_FULL_SESSION=true KDE_SESSION_VERSION=6
        set -- --xwayland --exit-with-session plasmashell
    else
        export XDG_CURRENT_DESKTOP=Hyprland
        export HYPRLAND_NO_SD_VARS=1 HYPRLAND_NO_SD_TARGET=1 HYPRLAND_NO_SD_NOTIFY=1
        hyprland_config
        launch=$(command -v start-hyprland || command -v Hyprland)
        set -- --no-global-shortcuts --no-kactivities --exit-with-session "$launch"
    fi
    "$kwin" --x11-display "$DISPLAY" --width "$width" --height "$height" --no-lockscreen "$@" 3<&- &
    desktop=$!
    ;;
*)
    fail "Unsupported nested desktop: $session"
    ;;
esac

listen_for_stop <&3 3<&- &
exec 3<&-
case "$session" in
gnome)
    await_service org.gnome.Shell
    await_service org.gnome.Mutter.DisplayConfig
    case "$viewer_mode" in
    gnome49)
        # Version 49's devkit has a fixed 1280x800 virtual monitor.
        GDK_BACKEND=x11 GDK_SCALE=1 gjs -c "$2" &
        viewer=$!
        ;;
    devkit)
        # The virtual monitor follows the viewer's content allocation.
        # GTK reserves a resize border even when fullscreen on bare Xvnc.
        # Remove it only for this viewer, leaving guest applications alone.
        viewer_config="$XDG_RUNTIME_DIR/devkit"
        mkdir -p "$viewer_config/gtk-4.0"
        cat > "$viewer_config/gtk-4.0/gtk.css" <<'CSS'
window, window.csd, window.solid-csd {
    margin: 0;
    padding: 0;
    border: none;
    box-shadow: none;
}
CSS
        XDG_CONFIG_HOME="$viewer_config" GDK_BACKEND=x11 GDK_SCALE=1 "$devkit" &
        viewer=$!
        ;;
    esac
    ;;
kde)
    await_service org.kde.plasmashell
    ;;
hyprland)
    # Seeing KWin's parent window does not mean Hyprland is working.
    # hyprctl looks only inside this desktop's private runtime dir.
    while ! hyprctl -i 0 monitors 2>/dev/null | grep -q '^Monitor '; do
        running "$desktop" "Hyprland"
        sleep 0.2
    done
    ;;
esac

if [ "$XDG_SESSION_TYPE" = x11 ]; then
    while ! xprop -root _NET_SUPPORTING_WM_CHECK | grep -q 0x; do
        running "$desktop" "GNOME Shell"
        sleep 0.1
    done
else
    await_window
    if [ -n "$viewer" ]; then
        xprop -id "$preview" -f _NET_WM_STATE 32a -set _NET_WM_STATE _NET_WM_STATE_FULLSCREEN
        echo "$viewer_mode" > "$XDG_RUNTIME_DIR/fleet-wayland-clipboard"
    else
        : > "$XDG_RUNTIME_DIR/fleet-wayland-clipboard"
    fi
    # No window manager runs on the outer display. Track its ConfigureNotify
    # events instead of polling the dimensions of every connected desktop.
    LC_ALL=C xev -root -event structure | while read -r event _; do
        if [ "$event" = ConfigureNotify ]; then
            xdotool windowsize "$preview" 100% 100% || exit
        fi
    done &
    xdotool windowsize "$preview" 100% 100% windowfocus "$preview"
fi
if [ "$session" = gnome ]; then
    # An initial resize while Shell is loading its backgrounds can leave
    # the startup overlay intercepting all clicks. Wait for the overview
    # before attaching the viewer. Some Shell profiles skip it entirely.
    n=0
    while [ "$n" -lt 20 ]; do
        if gdbus call --session --timeout 1 --dest org.gnome.Shell --object-path /org/gnome/Shell \
            --method org.freedesktop.DBus.Properties.Get org.gnome.Shell OverviewActive 2>/dev/null | grep -q true; then
            break
        fi
        running "$desktop" "GNOME Shell"
        [ -z "$viewer" ] || running "$viewer" "Mutter viewer"
        n=$((n + 1))
        sleep 0.1
    done
fi
: > "$XDG_RUNTIME_DIR/fleet-desktop-ready"
if [ -n "$viewer" ]; then
    # Mutter's viewer can disconnect before GNOME Shell has removed its
    # Xwayland sockets. On an explicit stop, keep D-Bus alive until the
    # compositor exits. A viewer crash should still end the session.
    status=0
    wait "$viewer" || status=$?
    [ -e "$XDG_RUNTIME_DIR/fleet-desktop-stopping" ] || exit "$status"
fi
wait "$desktop"
