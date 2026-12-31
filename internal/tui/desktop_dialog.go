package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	tea "github.com/charmbracelet/bubbletea"
)

// Match the GUI's immediate feedback before starting a potentially costly
// install. The instance still assigns automatic names and checks for races.
func (p *fleetPage) desktopNameProblem(m *model, exceptID string) string {
	name := strings.TrimSpace(p.textInput.Value())
	if name == "" {
		if exceptID != "" {
			return "Name cannot be empty"
		}
		return ""
	}
	for _, d := range m.runtime[rtKey(p.dlg.fleet, p.dlg.inst)].GetDesktops() {
		if d.GetId() != exceptID && d.GetName() == name {
			return "A desktop with this name already exists."
		}
	}
	return ""
}

// One probe belongs to one New session dialog. Neither changing the selected
// environment nor switching the session type triggers a package install.
type desktopOptions struct {
	reply   *fleetgrpc.ListDesktopEnvironmentsReply
	idx     int
	problem string
}

type desktopOptionsMsg struct {
	target *desktopOptions
	reply  *fleetgrpc.ListDesktopEnvironmentsReply
	err    error
}

func (p *fleetPage) loadDesktopOptions() tea.Cmd {
	target := &desktopOptions{}
	p.newSession.options = target
	req := &fleetgrpc.ListDesktopEnvironmentsRequest{Fleet: p.dlg.fleet, Instance: p.dlg.inst}
	endpoint := armadaCurrentKey()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		svc, err := desktopClient(ctx, endpoint)
		if err != nil {
			return desktopOptionsMsg{target: target, err: err}
		}
		reply, err := svc.ListDesktopEnvironments(ctx, req)
		return desktopOptionsMsg{target: target, reply: reply, err: err}
	}
}

func (o *desktopOptions) apply(reply *fleetgrpc.ListDesktopEnvironmentsReply, err error) {
	if err != nil {
		o.problem = desktopError(err)
		return
	}
	if len(reply.GetEnvironments()) == 0 {
		o.problem = "No desktop environments available for this instance."
		return
	}
	o.reply = reply
	// Match the GUI: prefer an installed desktop, then one that can be
	// installed. Leave unsupported entries in the cycle to show why.
	found := false
	for i, env := range reply.GetEnvironments() {
		if env.GetUnavailableReason() != "" {
			continue
		}
		if !found || env.GetInstalled() {
			o.idx, found = i, true
		}
		if env.GetInstalled() {
			break
		}
	}
}

func (o *desktopOptions) cycle(step int) {
	if n := len(o.reply.GetEnvironments()); n > 0 {
		o.idx = (o.idx + n + step) % n
	}
}

func (o *desktopOptions) current() *fleetgrpc.DesktopEnvironment {
	if o.reply == nil {
		return nil
	}
	return o.reply.GetEnvironments()[o.idx]
}

func (o *desktopOptions) view() string {
	if o.problem != "" {
		return errorStyle.Render(o.problem)
	}
	env := o.current()
	if env == nil {
		return dimStyle.Render("Checking desktop environments…")
	}
	body := dialogLabel.Render("Desktop: ") + " " + selectedStyle.Render("[ "+desktopText(env.GetName())+" ]")
	body += dimStyle.Render(fmt.Sprintf("  %d/%d", o.idx+1, len(o.reply.GetEnvironments())))
	if reason := env.GetUnavailableReason(); reason != "" {
		return body + "\n" + errorStyle.Render(desktopText(reason))
	}
	detail := "Installs on first use"
	if env.GetInstalled() {
		detail = "Installed"
	}
	if distro := desktopText(o.reply.GetDistro()); distro != "" {
		detail += " · " + distro
	}
	return body + "\n" + dimStyle.Render(detail)
}
