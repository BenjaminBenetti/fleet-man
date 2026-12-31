# Keep existing forwarded agents, but don't let Xfce start or shut down
# agents whose sockets may be in the user's shared home directory.
if command -v xfconf-query >/dev/null 2>&1; then
    for agent in gpg-agent ssh-agent; do
        xfconf-query -c xfce4-session -p "/startup/$agent/enabled" -n -t bool -s false
    done
    if command -v xfce4-screensaver >/dev/null 2>&1; then
        xfconf-query -c xfce4-screensaver -p /lock/enabled -n -t bool -s false
    fi
fi
exec startxfce4
