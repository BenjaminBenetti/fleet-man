package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Each dialog gets its own probe, so a late reply cannot change the choices
// on another fleet or after an Armada switch. Probe the daemon's host, not
// the computer running the TUI.
type acceleratorOptions struct {
	reply *fleetgrpc.ListAcceleratorsReply
	err   error
}

type acceleratorsMsg struct {
	target *acceleratorOptions
	reply  *fleetgrpc.ListAcceleratorsReply
	err    error
}

var listAcceleratorsRemote = func() (*fleetgrpc.ListAcceleratorsReply, error) {
	var reply *fleetgrpc.ListAcceleratorsReply
	err := mutate(func(ctx context.Context, svc fleetgrpc.FleetServiceClient) error {
		var err error
		reply, err = svc.ListAccelerators(ctx, &fleetgrpc.ListAcceleratorsRequest{})
		return err
	})
	return reply, err
}

func (o *acceleratorOptions) load() tea.Cmd {
	return func() tea.Msg {
		reply, err := listAcceleratorsRemote()
		return acceleratorsMsg{target: o, reply: reply, err: err}
	}
}

func (p *fleetPage) updateAccelerator(m *model, key tea.KeyMsg) tea.Cmd {
	f := m.st.Fleets[p.dlg.fleet]
	if f == nil {
		m.message = fmt.Sprintf("Fleet %s not found", p.dlg.fleet)
		return nil
	}
	prev := f.Settings
	old := prev.Accelerator
	opts := p.editFleet.accelerators
	var next string
	switch key.String() {
	case "r":
		p.editFleet.accelerators = &acceleratorOptions{}
		return p.editFleet.accelerators.load()
	case " ", "enter", "x":
		if old == "" {
			next = "auto"
		}
	case "left", "h", "right", "l":
		// Auto also covers a target cluster with a GPU, so offer it
		// even when the Docker host has no devices.
		ids := []string{"", "auto"}
		for _, device := range opts.reply.GetDevices() {
			ids = append(ids, device.GetId())
		}
		idx := slices.Index(ids, old)
		if idx < 0 {
			// The saved device is no longer attached. Keep it in this
			// cycle until the user deliberately changes the selection.
			idx = len(ids)
			ids = append(ids, old)
		}
		step := 1
		if isDialogLeftKey(key.String()) {
			step = -1
		}
		next = ids[(idx+step+len(ids))%len(ids)]
	default:
		return nil
	}
	if status.Code(opts.err) == codes.Unimplemented {
		m.message = "Update the Fleet daemon to attach an accelerator."
		return nil
	}
	// SetFleetSettings replaces all fields. Start with the latest watched
	// settings so a GPU toggle preserves another client's changes.
	f.Settings.Accelerator = next
	warnings, err := setFleetSettingsRemote(p.dlg.fleet, f.Settings, &prev)
	if err != nil {
		f.Settings.Accelerator = old
		m.message = fmt.Sprintf("Failed to save accelerator setting: %v", err)
	} else {
		p.noteSaveWarnings(m, warnings)
		m.message = p.savedMessage("")
	}
	return nil
}

func (p *fleetPage) acceleratorName(id string) string {
	if opts := p.editFleet.accelerators; opts != nil {
		for _, device := range opts.reply.GetDevices() {
			if device.GetId() == id {
				return desktopText(device.GetName())
			}
		}
	}
	return ""
}

func (p *fleetPage) renderAccelerator(choice string) string {
	switch choice {
	case "":
		choice = "Off"
	case "auto":
		choice = "Auto"
	default:
		// Keep the model number visible in the short field. The footer
		// shows the full name, memory and any device disambiguator.
		if name := p.acceleratorName(choice); name != "" {
			choice, _, _ = strings.Cut(name, " · ")
			choice = strings.TrimSuffix(choice, " (Docker runtime)")
			if ansi.StringWidth(choice) > 18 {
				brand, model, _ := strings.Cut(choice, " ")
				if brand == "AMD" || brand == "NVIDIA" || brand == "Intel" {
					choice = model
				}
			}
		}
		choice = ansi.Truncate(desktopText(choice), 18, "…")
	}
	field := "[ " + choice + " ]"
	if p.dlg.row == editFleetRowAccelerator {
		field = selectedStyle.Render(field)
	}
	return dialogLabel.Render("Attach an accelerator ") + field
}

func (p *fleetPage) acceleratorFooter(id string) string {
	opts := p.editFleet.accelerators
	detail := ""
	applies := "Applies on create or rebuild."
	switch {
	case opts == nil || (opts.reply == nil && opts.err == nil):
		detail = "Checking the daemon's devices…"
	case status.Code(opts.err) == codes.Unimplemented:
		detail = "Update the Fleet daemon to use this setting."
	case opts.err != nil:
		detail = "Device check failed — " + desktopText(status.Convert(opts.err).Message())
	case id != "" && id != "auto":
		applies = "Docker only. Applies on create or rebuild."
		detail = p.acceleratorName(id)
		if detail == "" {
			detail = "This device was not detected on the host."
		}
	case opts.reply.GetUnavailableReason() != "":
		detail = desktopText(opts.reply.GetUnavailableReason())
		if id == "auto" {
			detail += "\n  Auto can still use a Kubernetes GPU."
		}
	default:
		detail = "Auto requests a GPU on Docker or Kubernetes."
	}
	return "  " + dimStyle.Render(detail) + "\n  " + dimStyle.Render(applies) + "\n"
}
