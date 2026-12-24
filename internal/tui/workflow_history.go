package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
	tea "github.com/charmbracelet/bubbletea"
)

type workflowHistory struct {
	open                     bool
	fleet, name, id, message string
	runs                     []*fleetgrpc.WorkflowRunSummary
	selection, scroll        int
	lines                    []string
	// status is the open run's; confirmStop: S was pressed once.
	status      string
	confirmStop bool
}

// workflowStopMsg is the reply to stopping run id.
type workflowStopMsg struct {
	fleet, name, id, status string
	err                     error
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

// stop stops the open run. The daemon waits a little for the run's actor, so
// it gets longer than a mutation.
func (h workflowHistory) stop() tea.Cmd {
	return func() tea.Msg {
		m := workflowStopMsg{fleet: h.fleet, name: h.name, id: h.id}
		ctx, cancel := context.WithTimeout(context.Background(), 3*mutationTimeout)
		defer cancel()
		conn, err := dialMutation(ctx)
		if err == nil {
			var res *fleetgrpc.StopWorkflowRunReply
			res, err = conn.Service().StopWorkflowRun(ctx, &fleetgrpc.StopWorkflowRunRequest{Fleet: h.fleet, RunId: h.id})
			m.status = res.GetStatus()
		}
		m.err = err
		return m
	}
}

func (p *fleetPage) updateWorkflowHistory(m *model, msg tea.Msg) tea.Cmd {
	h := &p.workflowEditor.history
	switch msg := msg.(type) {
	case workflowStopMsg:
		if msg.id != h.id || msg.fleet != h.fleet || msg.name != h.name {
			return nil
		}
		if msg.err != nil {
			h.message = "Stop: " + msg.err.Error()
			return nil
		}
		h.message = "Run " + msg.status
		return h.fetch()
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
			h.status = workflowRunStatus(msg.data)
			h.scroll = min(h.scroll, max(0, len(h.lines)-1))
		}
		h.selection = min(h.selection, max(0, len(h.runs)-1))
	case tea.KeyMsg:
		// S asks first; any other key keeps the run going.
		if h.confirmStop {
			h.confirmStop = false
			if msg.String() == "S" {
				h.message = "Stopping…"
				return h.stop()
			}
			h.message = ""
			if msg.String() == "esc" || msg.String() == "q" {
				return nil
			}
		}
		switch msg.String() {
		case "S":
			if h.id != "" && h.status == "running" {
				h.confirmStop = true
				h.message = "Stop this run? Its unfinished stages are cancelled and its instances destroyed, with any work in them that was not pushed. S again to stop, esc to keep it."
			}
		case "esc", "q":
			if h.id == "" {
				h.open = false
			} else {
				h.id, h.status = "", ""
				h.scroll = 0
				return h.fetch()
			}
		case "r":
			return h.fetch()
		case "enter":
			if h.id == "" && len(h.runs) > 0 {
				h.id = h.runs[h.selection].RunId
				h.lines, h.status = nil, ""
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

// workflowRunStatus is a run snapshot's status.
func workflowRunStatus(data []byte) string {
	var r struct{ Status string }
	_ = json.Unmarshal(data, &r)
	return r.Status
}

func workflowRunLines(data []byte) ([]string, string) {
	var r struct {
		Status, Failure string
		Round           int
		Result          json.RawMessage
		// Definition says which stages start a workflow.
		Definition struct {
			Stages map[string]struct{ Start *fleet.WorkflowStart }
		}
		Pending map[string][]string `json:"pending_inputs"`
		// StartedBy is the start stage's visit that started the run, if one did.
		StartedBy *struct {
			RunID           string `json:"run_id"`
			Workflow, Stage string
			Round           int
		} `json:"started_by"`
		Notifications []struct {
			Stage, Message string
			Round          int
		}
		Visits []struct {
			Stage, Instance, Session, Status, Error, Decision, Waiting string
			Round                                                      int
			Output                                                     json.RawMessage
			// StartedRun is the run a start stage waits for.
			StartedRun string `json:"started_run"`
			Questions  []json.RawMessage
		}
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, err.Error()
	}
	lines := []string{fmt.Sprintf("%s   ·   round %d", r.Status, r.Round)}
	if by := r.StartedBy; by != nil {
		lines = append(lines, fmt.Sprintf("Started by workflow %s   run %s   stage %s (round %d)", by.Workflow, by.RunID, by.Stage, by.Round))
	}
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
		output := string(v.Output)
		if start := r.Definition.Stages[v.Stage].Start; start != nil {
			where = "  ▶ start stage for workflow " + start.Workflow
			// Its result says which run it started, once it did and, if it
			// waited, how that run ended.
			var started struct {
				RunID           string `json:"run_id"`
				Status, Failure string
				Result          json.RawMessage
			}
			if json.Unmarshal(v.Output, &started) == nil && started.RunID != "" {
				where = "  ▶ started workflow " + start.Workflow + "   run " + started.RunID
				output = ""
				if started.Status != "" {
					where += "   " + started.Status
					output = strings.TrimSpace(started.Failure + " " + string(started.Result))
				}
			} else if v.StartedRun != "" {
				where = "  ▶ started workflow " + start.Workflow + "   run " + v.StartedRun
				if v.Status == "running" {
					where += "   waiting for it to end"
				}
			}
		} else if v.Instance == "" {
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
		for _, s := range []string{v.Error, v.Waiting, v.Decision, output} {
			if s != "" {
				lines = append(lines, "  "+s)
			}
		}
	}
	return lines, ""
}

func (h workflowHistory) draw(p *workflowPanel) {
	p.line(dialogTitle.Render("Runs  /  " + h.name))
	buttons := []workflowButton{{"Back", "esc"}, {"Refresh", "r"}, {"↑", "k"}, {"↓", "j"}}
	if h.id != "" && h.status == "running" {
		buttons = append(buttons, workflowButton{"Stop", "S"})
	}
	p.buttons(buttons...)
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
