//go:build !nok8s

package gui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/gui/plugins"
)

// ErrNotRunning reports that there is no GUI to ask.
var ErrNotRunning = errors.New("the GUI is not running: start it with `fleet gui`")

// InstallPluginSDK puts what plugins are written by in the plugins folder.
func InstallPluginSDK() error {
	app, err := appDir()
	if err != nil {
		return err
	}
	return plugins.InstallSDK(app)
}

// Running reports whether the user has the GUI open.
func Running() bool {
	_, err := findRunning()
	return err == nil
}

// findRunning reads how to reach the GUI that is running.
func findRunning() (running, error) {
	f, held, err := takeLock()
	if f != nil {
		_ = f.Close()
	}
	if err != nil {
		return running{}, ErrNotRunning
	}
	if !held {
		return running{}, ErrNotRunning
	}
	var r running
	raw, err := os.ReadFile(lockPath())
	if err != nil || json.Unmarshal(raw, &r) != nil || r.Addr == "" {
		return running{}, errors.New("the GUI is still starting")
	}
	return r, nil
}

// Ask has the running GUI's window do something.
func Ask(ctx context.Context, what string, params any, result any) error {
	r, err := findRunning()
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]any{"what": what, "params": params})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+r.Addr+"/ask?token="+url.QueryEscape(r.Token), bytes.NewReader(body))
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return errors.New("the running GUI is an older one: close it and start it again")
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the GUI answered %s", resp.Status)
	}
	var reply struct {
		Result json.RawMessage `json:"result"`
		Error  string          `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&reply); err != nil {
		return err
	}
	if reply.Error != "" {
		return errors.New(reply.Error)
	}
	if result == nil || len(reply.Result) == 0 {
		return nil
	}
	return json.Unmarshal(reply.Result, result)
}
