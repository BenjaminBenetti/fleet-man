package fleetlaunch

// RootApplicationArgv is used only after the session user was denied
// access to the engine. Do not inherit that user's kubeconfig, plugins or
// PATH, or run a user-writable fallback copy with elevated privileges.
func RootApplicationArgv() []string {
	return []string{"/bin/sh", "-c", `export PATH=/usr/bin:/bin
` + codexAdminPath + `
admin_path /usr/bin/fleet || exit 1
exec env -i HOME=/root PATH="$PATH" /usr/bin/fleet appview`}
}
