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
	"time"
	"unicode/utf8"
)

// waylandClipboard runs only on an explicit clipboard request from the
// viewer. Use TigerVNC's clipboard for X11 desktops and Mutter's devkit.
func waylandClipboard(ctx context.Context, base, id, direction string, size int, in io.Reader, out io.Writer) error {
	live, err := sessions(base, true)
	if err != nil {
		return err
	}
	idx := slices.IndexFunc(live, func(s Session) bool { return s.ID == id })
	if idx == -1 {
		return errMissing
	}
	run := filepath.Join(base, id, "run")
	if _, err := os.Stat(filepath.Join(run, "fleet-wayland-clipboard")); errors.Is(err, os.ErrNotExist) {
		return errClipboardUnsupported
	} else if err != nil {
		return err
	}
	display := "wayland-0"
	if live[idx].Environment == "hyprland" {
		// wayland-0 belongs to the parent compositor.
		display = "wayland-1"
	}
	// Do not inherit WAYLAND_SOCKET or the caller's display/session bus.
	env := []string{"XDG_RUNTIME_DIR=" + run, "WAYLAND_DISPLAY=" + display}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	if direction == "set" {
		text := make([]byte, size)
		if _, err := io.ReadFull(in, text); err != nil {
			return fmt.Errorf("reading desktop clipboard text: %w", err)
		}
		if err := validateClipboardText(text); err != nil {
			return err
		}
		cmd = exec.CommandContext(ctx, "wl-copy", "--type", "text/plain;charset=utf-8")
		cmd.Env = env
		cmd.Stdin = bytes.NewReader(text)
		// wl-copy keeps the selection alive after returning. Leave stdout
		// and stderr on /dev/null so it cannot hold open the exec stream.
		err = cmd.Run()
	} else {
		cmd = exec.CommandContext(ctx, "wl-paste", "--no-newline", "--type", "text")
		cmd.Env = env
		r, pipeErr := cmd.StdoutPipe()
		if pipeErr != nil {
			return pipeErr
		}
		if err = cmd.Start(); err == nil {
			text, readErr := io.ReadAll(io.LimitReader(r, MaxClipboardBytes+1))
			_ = r.Close()
			err = cmd.Wait()
			if readErr != nil {
				return readErr
			}
			if err := validateClipboardText(text); err != nil {
				return err
			}
			if err == nil {
				_, err = out.Write(text)
				return err
			}
		}
	}
	if errors.Is(err, exec.ErrNotFound) {
		return errors.New("install wl-clipboard in the instance to transfer clipboard text")
	}
	if ctx.Err() != nil {
		return errors.New("could not access the desktop clipboard, focus an application and try again")
	}
	if err != nil {
		return fmt.Errorf("could not %s desktop clipboard text: %w", direction, err)
	}
	return nil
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
