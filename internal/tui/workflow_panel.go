package tui

import (
	"fmt"
	"image"
	"maps"
	"slices"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Hit rectangles use terminal cells from the very same rows we paint.
type workflowPanel struct {
	width, height int
	origin        image.Point
	lines         []string
	hits          []workflowHit
}

func (p *workflowPanel) hit(rect image.Rectangle, action, value string, index int) {
	rect = rect.Intersect(image.Rect(0, 0, p.width, p.height))
	if !rect.Empty() {
		p.hits = append(p.hits, workflowHit{rect.Add(p.origin), action, value, index})
	}
}

// YAML names are user-supplied. Keep each logical row on one terminal row
// so its click target and everything below it stay aligned.
var workflowInline = strings.NewReplacer("\n", " ", "\r", " ", "\t", " ")

func (p *workflowPanel) line(text string) {
	text = workflowInline.Replace(text)
	p.lines = append(p.lines, ansi.Truncate(text, p.width, "…"))
}

func (p *workflowPanel) hint(text string) {
	for _, line := range strings.Split(wrapToWidth(text, p.width), "\n") {
		p.line(dimStyle.Render(line))
	}
}

type workflowButton struct{ label, key string }

func (p *workflowPanel) buttons(buttons ...workflowButton) {
	var row string
	x := 0
	for _, button := range buttons {
		label := "[" + button.label + "]"
		w := lipgloss.Width(label)
		if x > 0 && x+w > p.width {
			p.line(row)
			x, row = 0, ""
		}
		y := len(p.lines)
		p.hit(image.Rect(x, y, x+w, y+1), "key", button.key, 0)
		row += sessionStyle.Render(label) + " "
		x += w + 1
	}
	if row != "" {
		p.line(row)
	}
}
func (p *workflowPanel) clickable(text, action, value string, index int) {
	y := len(p.lines)
	p.hit(image.Rect(0, y, lipgloss.Width(workflowInline.Replace(text)), y+1), action, value, index)
	p.line(text)
}

func (p *fleetPage) viewWorkflowEditor(m *model) string {
	e := &p.workflowEditor
	left := 0
	if m.width >= 80 {
		left = min(38, m.width/3)
	}
	panel := workflowPanel{width: max(1, m.width-left-4), height: max(1, m.height-2), origin: image.Pt(left+2, 1)}
	panel.hit(image.Rect(0, 0, panel.width, panel.height), "canvas", "", 0)
	if e.history.open {
		e.history.draw(&panel)
	} else {
		e.drawEditor(&panel, e.fleetWorkflows(m))
	}
	e.hits = panel.hits
	body := strings.Join(panel.lines[:min(len(panel.lines), panel.height)], "\n")
	frame := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(activeTheme.Border).Padding(0, 1).
		Width(panel.width + 2).Height(panel.height).MaxWidth(m.width - left).MaxHeight(m.height).Render(body)
	if left == 0 {
		return frame
	}
	nav := *m
	nav.width = left
	nav.message = ""
	tree := lipgloss.NewStyle().Width(left).MaxWidth(left).MaxHeight(m.height).Render(p.viewFleetList(&nav))
	return lipgloss.JoinHorizontal(lipgloss.Top, tree, frame)
}

// drawEditor draws the draft or its open form. workflows are the fleet's.
func (e *workflowEditor) drawEditor(p *workflowPanel, workflows []fleet.Workflow) {
	header := dialogTitle.Render("Workflow  /  " + e.draft.Name)
	if e.dirty {
		header += dimStyle.Render("  unsaved")
	}
	p.line(header)
	if e.op != "" {
		e.drawForm(p)
		e.drawGraph(p, p.height-len(p.lines), workflows)
		return
	}
	buttons := []workflowButton{{"+ Stage", "a"}}
	if e.selected != "" {
		buttons = append(buttons, workflowButton{"Decision", "D"}, workflowButton{"Stage actions", "M"})
	}
	single := "Single instance: on"
	if e.draft.InstancePerStage {
		single = "Single instance: off"
	}
	memory := "Memory: no limit"
	if e.draft.MemoryLimitGB > 0 {
		memory = "Memory: " + formatGB(e.draft.MemoryLimitGB) + " GB"
	}
	buttons = append(buttons, workflowButton{single, "I"}, workflowButton{memory, "L"}, workflowButton{stageTimeoutButton(e.draft.StageTimeoutMinutes), "T"}, workflowButton{e.returnsButton(), "R"}, workflowButton{"Save", "s"})
	if e.original != "" {
		buttons = append(buttons, workflowButton{"Runs", "H"})
	}
	buttons = append(buttons, workflowButton{"Close", "close"})
	p.buttons(buttons...)
	hint := "Click a stage to inspect it. Click or drag its [+] to another stage."
	if e.wireFrom != "" {
		hint = e.wireFrom + " → Choose the stage that should receive this result."
		if e.wireHover != "" && e.wireHover != e.wireFrom {
			hint = e.wireFrom + " → " + e.wireHover + "   Release to connect."
		}
	}
	status := dimStyle.Render(hint)
	if e.message != "" {
		status = messageStyle.PaddingTop(0).Render(e.message)
	}
	if e.wireFrom != "" {
		y := len(p.lines)
		cancel := "[Cancel link]"
		p.hit(image.Rect(0, y, len(cancel), y+1), "key", "esc", 0)
		status = sessionStyle.Render(cancel) + " " + status
	}
	p.line(status)

	// Reserve the same canvas space when a port is pressed so a stationary
	// pointer still refers to the same node on release.
	available := p.height - len(p.lines)
	graphHeight := min(max(3, available*3/5), max(0, available-2))
	graphStart := len(p.lines)
	e.drawGraph(p, graphHeight, workflows)
	// Leave a small gap below short graphs. Tall graphs pan with stage selection.
	if len(p.lines) > graphStart {
		p.line("")
	}
	if st, ok := e.draft.Stages[e.selected]; ok {
		title := e.selected + "  ·  " + agentLabel(st.Agent)
		if st.Notify != nil {
			title = e.selected + "  ·  ✉ notify"
		}
		if st.Start != nil {
			title = e.selected + "  ·  " + startChoice
		}
		if e.selected == e.draft.EntryStage {
			title += "  ·  entry stage"
		}
		p.line(sessionStyle.Render(title))
		if st.SwitchOn != "" {
			p.line(dialogLabel.Render("◇ Decision on " + st.SwitchOn))
			for _, value := range slices.Sorted(maps.Keys(st.Routes)) {
				r := st.Routes[value]
				if r.ReturnTo != "" {
					p.line(fmt.Sprintf("%s ↶ %s  ·  max %d → %s", value, r.ReturnTo, r.MaxReturns, r.OnLimit))
				} else {
					p.line(value + " → " + r.Finish)
				}
			}
		}
		if st.Notify != nil {
			message := strings.TrimSpace(st.Notify.Message)
			if message == "" {
				message = dimStyle.Render("(empty: says the run reached " + e.selected + ")")
			}
			p.line(dimStyle.Render("Message: ") + message)
		}
		if st.Start != nil {
			p.line(dimStyle.Render("Starts: ") + st.Start.Workflow)
			if !slices.Contains(e.startTargets(workflows), st.Start.Workflow) {
				for _, line := range strings.Split(wrapToWidth("missing: the fleet has no such workflow", p.width), "\n") {
					p.line(messageStyle.PaddingTop(0).Render(line))
				}
			}
			if st.Start.Wait {
				p.line(dimStyle.Render("Waits until that run has ended"))
			} else {
				p.line(dimStyle.Render("Does not wait for that run"))
			}
		}
		if prompt := strings.TrimSpace(st.Prompt); prompt != "" {
			first, _, more := strings.Cut(prompt, "\n")
			if more {
				first += " …"
			}
			p.line(dimStyle.Render("Instructions: ") + first)
		}
		if d, dec, ok := e.draft.DecisionAfter(e.selected); ok {
			p.line(dialogLabel.Render("◇ Decision " + d + " on " + dec.Field))
			for _, value := range slices.Sorted(maps.Keys(dec.Cases)) {
				c := dec.Cases[value]
				switch {
				case c.To != "":
					p.line(value + " → " + c.To)
				case c.Finish != "":
					p.line(value + " → " + c.Finish)
				default:
					p.line(fmt.Sprintf("%s ↶ %s  ·  max %d → %s", value, c.ReturnTo, c.MaxReturns, c.OnLimit))
				}
			}
		}
		if st.Back != nil {
			p.line(backText(e.selected, *st.Back))
		}
		var when []string
		for _, g := range e.draft.Guards(e.selected) {
			when = append(when, "decision "+g.Decision+" is "+strings.Join(g.Cases, " or "))
		}
		if len(when) > 0 {
			p.line(dimStyle.Render("Runs only when " + strings.Join(when, ", or ")))
		}
		if len(st.Inputs)+len(st.ReturnInputs) > 0 {
			p.line(dimStyle.Render("Receives  ·  click a name to rename"))
		}
		for _, k := range slices.Sorted(maps.Keys(st.Inputs)) {
			p.clickable(k+" ← "+st.Inputs[k], "input", k, 0)
		}
		for _, k := range slices.Sorted(maps.Keys(st.ReturnInputs)) {
			p.clickable("↶ "+k+" ← "+st.ReturnInputs[k], "input", k, 0)
		}
	}
	if len(p.lines)+1 < p.height {
		p.line("")
		if st := e.draft.Stages[e.selected]; st.Start != nil {
			p.hint("↑↓ stage   a add   c connect   m workflow   W wait   M actions   I single instance   L memory   T timeout   R returns   s save   esc close")
		} else if st.Notify != nil {
			p.hint("↑↓ stage   a add   c connect   m message   B back   M actions   I single instance   L memory   T timeout   R returns   s save   esc close")
		} else {
			p.hint("↑↓ stage   a add   c connect   D decision   B back   M actions   I single instance   L memory   T timeout   R returns   s save   esc close")
		}
	}
}

func (e *workflowEditor) drawForm(p *workflowPanel) {
	f := e.fields[len(e.values)]
	p.line(dialogLabel.Render(f.label))
	if f.hint != "" {
		p.hint(f.hint)
	}
	if (e.op == "connect" || e.op == "previous") && len(e.values) == 1 {
		source, target := e.selected, e.values[0]
		if e.op == "previous" {
			source, target = target, source
		}
		reader := "agent"
		if e.draft.Stages[target].Start != nil {
			reader = "started workflow"
		}
		p.hint(fmt.Sprintf("%s gets %s’s result under this name. Accept %q or type the key the %s expects.", target, source, e.input.Placeholder, reader))
	}
	if e.op == "rename" && len(e.values) == 1 {
		if e.draft.Stages[e.selected].Start != nil {
			p.hint("This is the key the started workflow reads in its trigger payload.")
		} else {
			p.hint("This is the key the receiving agent reads in its input JSON.")
		}
	}
	if f.choices == nil {
		e.input.Width = max(1, p.width-2)
		p.line(e.input.View())
		p.buttons(workflowButton{"OK", "enter"}, workflowButton{"Cancel", "esc"})
	} else {
		start := max(0, min(e.choice-2, len(f.choices)-5))
		for i := start; i < min(start+5, len(f.choices)); i++ {
			text := "  " + f.choices[i]
			if i == e.choice {
				text = selectedStyle.Render("› " + f.choices[i])
			}
			p.clickable(text, "choice", "", i)
		}
		if len(f.choices) > 5 {
			p.buttons(workflowButton{"↑", "k"}, workflowButton{"↓", "j"}, workflowButton{"Cancel", "esc"})
		} else {
			p.buttons(workflowButton{"Cancel", "esc"})
		}
	}
	if e.message != "" {
		p.line(messageStyle.PaddingTop(0).Render(e.message))
	}
	p.line("")
}
