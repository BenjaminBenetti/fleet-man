package bridge

import (
	"encoding/json"

	"github.com/BenjaminBenetti/fleet-man/internal/gui/plugins"
)

// Plugin registries: Git repositories that offer plugins, which the window
// lists, installs from and updates from on the user's click
// (internal/gui/plugins/registry.go). Their snapshot is pushed as
// "registries" whenever it changes.

func (b *Bridge) registerRegistries() {
	r := func() *plugins.Registries { return b.svc.registries }
	b.on("registries.get", func(c *Call, _ json.RawMessage) (any, error) {
		return r().Snapshot(c.ctx), nil
	})
	b.on("registries.add", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct{ URL, Branch string }
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		return r().Add(c.ctx, p.URL, p.Branch)
	})
	b.on("registries.remove", func(_ *Call, raw json.RawMessage) (any, error) {
		var p struct{ ID string }
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		return nil, r().Remove(p.ID)
	})
	b.on("registries.refresh", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct{ ID string }
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		return nil, r().Refresh(c.ctx, p.ID)
	})
	// check asks for a look for updates and answers at once; its outcome is
	// pushed.
	b.on("registries.check", func(*Call, json.RawMessage) (any, error) {
		r().Kick()
		return nil, nil
	})
	b.on("registries.install", func(c *Call, raw json.RawMessage) (any, error) {
		var p plugins.Install
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		return r().Install(c.ctx, p)
	})
	b.on("registries.update", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct{ Plugin, Commit, Content string }
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		return r().Update(c.ctx, p.Plugin, p.Commit, p.Content)
	})
}
