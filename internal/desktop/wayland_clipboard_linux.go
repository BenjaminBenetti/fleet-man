package desktop

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// desktopClipboard runs only on an explicit viewer request. Read the actual
// selection each time, including after reconnect and for applications that
// don't generate a TigerVNC clipboard event.
func desktopClipboard(ctx context.Context, base, id, direction string, size int, in io.Reader, out io.Writer) error {
	session, err := liveSession(base, id)
	if err != nil {
		return err
	}
	return transferClipboard(ctx, filepath.Join(base, id), session.Environment, direction, size, in, out)
}

func transferClipboard(ctx context.Context, dir, environment, direction string, size int, in io.Reader, out io.Writer) error {
	clip, err := sessionClipboard(dir, "/tmp", environment)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	if direction == "set" {
		text := make([]byte, size)
		if _, err := io.ReadFull(in, text); err != nil {
			return fmt.Errorf("reading desktop clipboard text: %w", err)
		}
		if err := validateClipboardText(text); err != nil {
			return err
		}
		err = clip.set(ctx, dir, text)
	} else {
		var text []byte
		text, err = clip.read(ctx)
		if err == nil {
			if err := validateClipboardText(text); err != nil {
				return err
			}
			_, err = out.Write(text)
			return err
		}
	}
	if ctx.Err() != nil {
		return errors.New("could not access the desktop clipboard, focus an application and try again")
	}
	if err != nil {
		return fmt.Errorf("could not %s desktop clipboard text: %w", direction, err)
	}
	return nil
}

type guestClipboard struct {
	x11 bool
	env []string
}

func sessionClipboard(dir, tmp, desktop string) (guestClipboard, error) {
	run := filepath.Join(dir, "run")
	marker, err := os.ReadFile(filepath.Join(run, "fleet-wayland-clipboard"))
	wayland := err == nil
	if !wayland && !errors.Is(err, os.ErrNotExist) {
		return guestClipboard{}, err
	}

	// Mutter's devkit relays clipboard changes asynchronously. Access its
	// inner Xwayland directly to avoid stale pastes and the temporary focus
	// change caused by wl-copy on compositors without data-control support.
	// An earlier supervisor did not mark devkit desktops as Wayland.
	devkit := strings.TrimSpace(string(marker)) == "devkit"
	if desktop == "gnome" {
		auth, _ := filepath.Glob(filepath.Join(run, ".mutter-Xwaylandauth.*"))
		if len(auth) == 1 && displayFile(auth[0], 0) != nil {
			if display := linkedDisplay(dir, tmp, 1024); display != "" && executable("xclip") != "" {
				return xClipboard(display, auth[0]), nil
			}
			devkit = devkit || !wayland
			wayland = true
		}
	}
	if wayland {
		if executable("wl-copy") == "" || executable("wl-paste") == "" {
			if devkit {
				return guestClipboard{}, errClipboardUnsupported
			}
			return guestClipboard{}, errors.New("install wl-clipboard in the instance to transfer clipboard text")
		}
		display := "wayland-0"
		if desktop == "hyprland" {
			// wayland-0 belongs to the parent compositor.
			display = "wayland-1"
		}
		// Never inherit WAYLAND_SOCKET, DISPLAY or the caller's session bus.
		return guestClipboard{env: []string{"XDG_RUNTIME_DIR=" + run, "WAYLAND_DISPLAY=" + display, "LC_ALL=C.UTF-8"}}, nil
	}
	if executable("xclip") == "" {
		// Preinstalled X11 desktops can still use TigerVNC's clipboard.
		return guestClipboard{}, errClipboardUnsupported
	}
	display, err := sessionXDisplay(dir, tmp)
	if errors.Is(err, os.ErrNotExist) {
		return guestClipboard{}, errClipboardUnsupported
	}
	if err != nil {
		return guestClipboard{}, err
	}
	return xClipboard(display, filepath.Join(dir, "Xauthority")), nil
}

func xClipboard(display, auth string) guestClipboard {
	return guestClipboard{x11: true, env: []string{"DISPLAY=" + display, "XAUTHORITY=" + auth, "LC_ALL=C.UTF-8"}}
}

func (clip guestClipboard) command(ctx context.Context, set bool, target string) *exec.Cmd {
	var cmd *exec.Cmd
	if clip.x11 {
		mode := "-out"
		if set {
			mode = "-in"
		}
		cmd = exec.CommandContext(ctx, "xclip", "-selection", "clipboard", "-target", target, mode)
	} else if set {
		cmd = exec.CommandContext(ctx, "wl-copy", "--type", "text/plain;charset=utf-8")
	} else {
		cmd = exec.CommandContext(ctx, "wl-paste", "--no-newline", "--type", target)
	}
	cmd.Env = clip.env
	return cmd
}

func (clip guestClipboard) read(ctx context.Context) ([]byte, error) {
	if !clip.x11 {
		return clip.readTarget(ctx, "text")
	}
	// Some X11 owners (including xclip itself) return arbitrary binary
	// data for every requested target. Check that they actually offer text.
	raw, err := clip.readTarget(ctx, "TARGETS")
	if err != nil {
		return nil, err
	}
	targets := strings.Split(string(raw), "\n")
	for _, target := range []string{"UTF8_STRING", "text/plain;charset=utf-8", "text/plain;charset=UTF-8", "text/plain", "TEXT", "STRING"} {
		if slices.Contains(targets, target) {
			return clip.readTarget(ctx, target)
		}
	}
	return nil, nil
}

func (clip guestClipboard) readTarget(ctx context.Context, target string) ([]byte, error) {
	cmd := clip.command(ctx, false, target)
	var diagnostic bytes.Buffer
	cmd.Stderr = &diagnostic
	r, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	text, readErr := io.ReadAll(io.LimitReader(r, MaxClipboardBytes+1))
	_ = r.Close()
	err = cmd.Wait()
	if readErr != nil {
		return nil, readErr
	}
	if len(text) > MaxClipboardBytes {
		return nil, validateClipboardText(text)
	}
	if err != nil && len(text) == 0 {
		// A desktop can have no selection yet, or only non-text content.
		// Do not treat a failed connection to the display as an empty result.
		msg := diagnostic.String()
		if strings.HasPrefix(msg, "Error: target "+target+" not available") ||
			strings.HasPrefix(msg, "Error: target STRING not available") ||
			strings.HasPrefix(msg, "Nothing is copied") ||
			strings.HasPrefix(msg, "Clipboard content is not available as requested type") {
			return nil, nil
		}
	}
	return text, err
}

func validateClipboardText(text []byte) error {
	if len(text) > MaxClipboardBytes {
		return errors.New("clipboard text exceeds 256 KiB")
	}
	if !utf8.Valid(text) || bytes.ContainsRune(text, 0) {
		return errors.New("clipboard must contain UTF-8 text")
	}
	return nil
}
