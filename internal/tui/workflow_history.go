package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
	tea "github.com/charmbracelet/bubbletea"
)

type workflowHistory struct {
	open                     bool
	fleet, name, id, message string
	runs                     []*fleetgrpc.WorkflowRunSummary
	selection, scroll        int
	lines                    []string
}
type workflowHistoryMsg struct {
	fleet, name, id string
	runs            []*fleetgrpc.WorkflowRunSummary
	data            []byte
	err             error
}

func (p *fleetPage) openWorkflowHistory() tea.Cmd {
	e := &p.workflowEditor
	e.history = workflowHistory{open: true, fleet: e.fleet, name: e.original}
	return e.history.fetch()
}

func (h workflowHistory) fetch() tea.Cmd {
	return func() tea.Msg {
		m := workflowHistoryMsg{fleet: h.fleet, name: h.name, id: h.id}
		m.err = mutate(func(ctx context.Context, svc fleetgrpc.FleetServiceClient) error {
			if h.id == "" {
				res, err := svc.ListWorkflowRuns(ctx, &fleetgrpc.ListWorkflowRunsRequest{Fleet: h.fleet, Workflow: h.name})
				m.runs = res.GetRuns()
				return err
			}
			res, err := fleetclient.ReadWorkflowRun(ctx, svc, &fleetgrpc.GetWorkflowRunRequest{Fleet: h.fleet, RunId: h.id})
			m.data = res
			return err
		})
		return m
	}
}

func (p *fleetPage) updateWorkflowHistory(m *model, msg tea.Msg) tea.Cmd {
	h := &p.workflowEditor.history
	switch msg := msg.(type) {
	case workflowHistoryMsg:
		if msg.id != h.id || msg.fleet != h.fleet || msg.name != h.name {
			return nil
		}
		h.message = ""
		if msg.err != nil {
			h.message = msg.err.Error()
			return nil
		}
		h.runs = msg.runs
		if h.id != "" {
			h.lines, h.message = workflowRunLines(msg.data)
			h.scroll = min(h.scroll, max(0, len(h.lines)-1))
		}
		h.selection = min(h.selection, max(0, len(h.runs)-1))
	case tea.KeyMsg:
		switch msg.String() {
		case "esc", "q":
			if h.id == "" {
				h.open = false
			} else {
				h.id = ""
				h.scroll = 0
				return h.fetch()
			}
		case "r":
			return h.fetch()
		case "enter":
			if h.id == "" && len(h.runs) > 0 {
				h.id = h.runs[h.selection].RunId
				h.lines = nil
				return h.fetch()
			}
		case "j", "down":
			if h.id != "" {
				h.scroll = min(max(0, len(h.lines)-1), h.scroll+1)
			} else {
				h.selection = min(max(0, len(h.runs)-1), h.selection+1)
			}
		case "k", "up":
			if h.id != "" {
				h.scroll = max(0, h.scroll-1)
			} else {
				h.selection = max(0, h.selection-1)
			}
		}
	}
	return nil
}

func workflowRunLines(data []byte) ([]string, string) {
	var r struct {
		Status, Failure string
		Round           int
		Result          json.RawMessage
		Pending         map[string][]string `json:"pending_inputs"`
		Notifications   []struct {
			Stage, Message string
			Round          int
		}
		Visits []struct {
			Stage, Instance, Session, Status, Error, Decision, Waiting string
			Round                                                      int
			Output                                                     json.RawMessage
			Questions                                                  []json.RawMessage
		}
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, err.Error()
	}
	lines := []string{fmt.Sprintf("%s   ·   round %d", r.Status, r.Round)}
	if r.Failure != "" {
		lines = append(lines, r.Failure)
	}
	for _, id := range slices.Sorted(maps.Keys(r.Pending)) {
		lines = append(lines, id+" waiting for "+strings.Join(r.Pending[id], ", "))
	}
	if len(r.Result) > 0 {
		lines = append(lines, "Result", string(r.Result))
	}
	if len(r.Notifications) > 0 {
		lines = append(lines, "Notifications")
		for _, n := range r.Notifications {
			lines = append(lines, fmt.Sprintf("  ✉ %s (round %d): %s", n.Stage, n.Round, n.Message))
		}
	}
	for _, v := range r.Visits {
		where := "  " + v.Instance
		if v.Instance == "" {
			where = "  notify stage"
		}
		if v.Session != "" {
			where += "   session " + v.Session
		}
		label := fmt.Sprintf("Round %d   %s   %s", v.Round, v.Stage, v.Status)
		if r.Status == "running" && v.Status == "running" && len(v.Questions) > 0 {
			label += agentQuestionStyle.Render("   Question")
		}
		lines = append(lines, label, where)
		for _, s := range []string{v.Error, v.Waiting, v.Decision, string(v.Output)} {
			if s != "" {
				lines = append(lines, "  "+s)
			}
		}
	}
	return lines, ""
}

func (h workflowHistory) draw(p *workflowPanel) {
	p.line(dialogTitle.Render("Runs  /  " + h.name))
	p.buttons(workflowButton{"Back", "esc"}, workflowButton{"Refresh", "r"}, workflowButton{"↑", "k"}, workflowButton{"↓", "j"})
	if h.message != "" {
		p.line(messageStyle.PaddingTop(0).Render(h.message))
	}
	if h.id != "" {
		p.line(h.id)
		for _, s := range h.lines[h.scroll:] {
			for _, line := range strings.Split(wrapToWidth(s, p.width), "\n") {
				p.line(line)
				if len(p.lines) >= p.height {
					return
				}
			}
		}
	} else if len(h.runs) == 0 {
		p.line("No runs yet.")
	} else {
		start := max(0, h.selection-max(1, p.height-len(p.lines)-1))
		for i := start; i < len(h.runs) && len(p.lines) < p.height; i++ {
			r := h.runs[i]
			text := r.RunId + "  " + r.Status
			if r.GetWaiting() != "" && r.Status == "running" {
				text = r.RunId + "  waiting for memory"
			}
			if n := r.GetNotifications(); n > 0 {
				text += fmt.Sprintf("  ✉ %d", n)
			}
			if r.GetWaitingForUser() {
				text += agentQuestionStyle.Render("  Question")
			}
			if i == h.selection {
				text = selectedStyle.Render("› " + text)
			}
			p.clickable(text, "run", "", i)
		}
	}
}
