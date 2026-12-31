package desktop_test

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/desktop"
)

// Query Wayland outputs inside the compositor. The outer Xvnc framebuffer
// alone can resize successfully while applications still see a fixed monitor.
// Install this test utility only after Fleet installed the selected desktops.
func (c instance) prepareGuestTools() {
	c.t.Helper()
	run(c.t, c.command(c.t.Context(), "root", []string{"sh", "-ec", `
		set -- /tmp/fleet-desktops-*/*/run/wayland-0
		[ -S "$1" ] || exit 0
		if command -v wayland-info >/dev/null; then exit 0; fi
		if command -v apt-get >/dev/null; then
			apt-get update -qq
			DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends wayland-utils
		elif command -v dnf >/dev/null; then
			dnf install -y --setopt=install_weak_deps=False wayland-utils
		elif command -v microdnf >/dev/null; then
			microdnf install -y --setopt=install_weak_deps=0 wayland-utils
		elif command -v pacman >/dev/null; then
			pacman -S --needed --noconfirm wayland-utils
		elif command -v apk >/dev/null; then
			apk add --no-cache wayland-utils
		elif command -v zypper >/dev/null; then
			zypper --non-interactive install --no-recommends wayland-utils
		fi
		command -v wayland-info
	`}))
}

// Resolve the guest display independently of the helper's clipboard choice.
// Hyprland runs inside a second compositor, so its applications use wayland-1.
func guestCommand(s desktop.Session, script string) []string {
	return []string{"sh", "-ec", `
		dir=/tmp/fleet-desktops-$(id -u)/$1
		export XDG_RUNTIME_DIR=$dir/run
		unset DISPLAY WAYLAND_DISPLAY
		if [ "$2" = hyprland ]; then
			export WAYLAND_DISPLAY=wayland-1
		elif [ -S "$XDG_RUNTIME_DIR/wayland-0" ]; then
			export WAYLAND_DISPLAY=wayland-0
		else
			export DISPLAY=$(cat "$dir/display") XAUTHORITY=$dir/Xauthority
		fi
	` + script, "sh", s.ID, s.Environment}
}

func (c instance) checkGuestSize(s desktop.Session, want size) {
	c.t.Helper()
	c.await(s, "guest size", guestCommand(s, `
		export LC_ALL=C
		if [ -n "$WAYLAND_DISPLAY" ]; then
			wayland-info | awk '
				/logical_width:/ {gsub(/,/, ""); print $2 "x" $4; exit}'
		else
			screen=$(xdpyinfo | awk '/dimensions:/ {print $2; exit}')
			wm=$(xprop -root -notype _NET_DESKTOP_GEOMETRY | awk '$2 == "=" {gsub(/,/, ""); print $3 "x" $4}')
			if [ "$screen" = "$wm" ]; then
				echo "$screen"
			else
				echo "X server $screen, window manager $wm"
			fi
		fi
	`), fmt.Sprintf("%dx%d\n", want.width, want.height))
}

// Round-trip with an independent guest client in each direction. Echoing
// through two helper calls would miss writes to a parent display's clipboard.
func (c instance) checkClipboard(s desktop.Session) {
	c.t.Helper()
	if s.Environment == "gnome" {
		c.focusDesktop(s)
	}
	out, in, closeStream := c.stream(desktop.ClipboardStreamArgs(s.ID), 30*time.Second)
	defer closeStream()
	receive := func() desktop.ClipboardFrame {
		c.t.Helper()
		got, err := desktop.ReadClipboardFrame(out)
		if err != nil {
			c.t.Fatalf("%s clipboard: %v", s.Name, err)
		}
		return got
	}
	expect := func(want desktop.ClipboardFrame) {
		c.t.Helper()
		if got := receive(); got != want {
			c.t.Fatalf("%s clipboard: want %+v, got %+v", s.Name, want, got)
		}
	}
	send := func(msg desktop.ClipboardFrame) {
		c.t.Helper()
		if _, err := in.Write(msg.Encode()); err != nil {
			c.t.Fatal(err)
		}
	}
	expect(desktop.ClipboardFrame{Code: desktop.ClipboardHello})
	text := "Fleet → " + s.ID + "\nRésumé 日本語 🐳"
	send(desktop.ClipboardFrame{Code: desktop.ClipboardSet, Text: text})
	expect(desktop.ClipboardFrame{})
	c.checkGuestClipboard(s, text)

	text = guestText(s)
	copyText := guestCommand(s, `
		if [ -n "$WAYLAND_DISPLAY" ]; then
			wl-copy --type 'text/plain;charset=utf-8' >/dev/null 2>&1
		else
			xclip -selection clipboard -in -target UTF8_STRING >/dev/null 2>&1
		fi
	`)
	c.sendText(copyText, text)
	send(desktop.ClipboardFrame{Code: desktop.ClipboardGet})
	expect(desktop.ClipboardFrame{Text: text})

	// No RFB notification in these nested displays. The app can copy the
	// exact same text again after the host clipboard has changed.
	if c.run(guestCommand(s, `
		if [ -n "$WAYLAND_DISPLAY" ]; then
			if [ "$(cat "$XDG_RUNTIME_DIR"/fleet-wayland-clipboard)" = gnome49 ] ||
					wayland-info 2>/dev/null | grep -Eq "(ext|zwlr)_data_control_manager_v1"; then
				printf 'watch'
			fi
		fi
	`)) == "watch" {
		send(desktop.ClipboardFrame{Code: desktop.ClipboardBeforeCopy})
		expect(desktop.ClipboardFrame{Text: text})
		send(desktop.ClipboardFrame{Code: desktop.ClipboardGet})
		expect(desktop.ClipboardFrame{Text: text})
		c.sendText(copyText, text)
		// wl-copy can detach before the compositor has notified observers.
		for deadline := time.Now().Add(time.Second); ; {
			send(desktop.ClipboardFrame{Code: desktop.ClipboardGet})
			got := receive()
			if got.Code == desktop.ClipboardChanged && got.Text == text {
				break
			}
			if got.Code != 0 || got.Text != text || time.Now().After(deadline) {
				c.t.Fatalf("%s: expected a fresh offer with identical text, got %+v", s.Name, got)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
}

func guestText(s desktop.Session) string {
	return "Γεια σας! " + s.Name + "\n✈️ こんにちは\n"
}

func (c instance) checkGuestClipboard(s desktop.Session, want string) {
	c.t.Helper()
	// A wl-paste client can wait indefinitely for keyboard focus during
	// compositor startup. Bound each native attempt within the poll budget.
	c.await(s, "guest clipboard", guestCommand(s, `
		if [ -n "$WAYLAND_DISPLAY" ]; then
			timeout 2 wl-paste --no-newline --type text
		else
			xclip -selection clipboard -out -target UTF8_STRING
		fi
	`), want)
}

func (c instance) sendText(args []string, text string) {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(c.t.Context(), 8*time.Second)
	defer cancel()
	cmd := c.command(ctx, "desk", args)
	cmd.Stdin = strings.NewReader(text)
	run(c.t, cmd)
}

// Compositors handle output and clipboard events asynchronously. Poll the
// actual state with a deadline instead of assuming a fixed startup delay.
func (c instance) await(s desktop.Session, what string, args []string, want string) {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(c.t.Context(), 7*time.Second)
	defer cancel()
	last := "no response"
	for {
		out, err := c.command(ctx, "desk", args).Output()
		if err == nil && string(out) == want {
			return
		}
		if exit, ok := err.(*exec.ExitError); ok {
			out = append(out, exit.Stderr...)
		}
		if ctx.Err() == nil {
			last = fmt.Sprintf("%q", out)
			if err != nil {
				last += " (" + err.Error() + ")"
			}
		}
		select {
		case <-ctx.Done():
			c.t.Fatalf("%s %s: want %q, got %s", s.Name, what, want, last)
		case <-time.After(125 * time.Millisecond):
		}
	}
}
