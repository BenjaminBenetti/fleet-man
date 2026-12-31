# Plasma's default task manager pins System Settings and Discover, even in
# minimal images without either program. Remove only missing default apps in
# our private profile, leaving distribution-specific launchers alone.
if command -v gdbus >/dev/null 2>&1; then
    (
        gdbus wait --session --timeout 20 org.kde.plasmashell || exit
        for _ in 1 2 3 4 5; do
            sleep 0.5
            gdbus call --session --dest org.kde.plasmashell --object-path /PlasmaShell \
                --method org.kde.PlasmaShell.evaluateScript '
                for (const panel of panels()) {
                    for (const taskbar of panel.widgets()) {
                        if (taskbar.type !== "org.kde.plasma.icontasks") continue
                        taskbar.currentConfigGroup = ["General"]
                        const defaults = "applications:systemsettings.desktop,applications:org.kde.discover.desktop,preferred://filemanager,preferred://browser"
                        const pins = String(taskbar.readConfig("launchers", defaults)).split(",")
                        const keep = pins.filter(pin => {
                            if (pin === "preferred://browser") return applicationExists(defaultApplication("browser"))
                            return !pin.startsWith("applications:") || applicationExists(pin.slice("applications:".length))
                        })
                        if (keep.length !== pins.length) {
                            const term = "org.kde.konsole.desktop"
                            if (applicationExists(term) && !keep.includes("applications:" + term))
                                keep.unshift("applications:" + term)
                            taskbar.writeConfig("launchers", keep)
                            taskbar.reloadConfig()
                        }
                        print("ready")
                    }
                }' | grep -q ready && break
        done
    ) </dev/null >/dev/null 2>&1 &
fi
exec "$@"
