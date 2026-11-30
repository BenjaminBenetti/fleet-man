package tui

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Arrange peers on the same row. Depth comes only from forward bindings.
func workflowLevels(w fleet.Workflow) [][]string {
	depths := map[string]int{}
	active := map[string]bool{}
	var depth func(string) int
	depth = func(id string) int {
		if n, ok := depths[id]; ok {
			return n
		}
		if active[id] {
			return 0
		}
		active[id] = true
		n := 0
		for _, ref := range w.Stages[id].Inputs {
			if src, ok := fleet.WorkflowSource(ref, "stages"); ok {
				n = max(n, depth(src)+1)
			}
		}
		delete(active, id)
		depths[id] = n
		return n
	}
	var levels [][]string
	for _, id := range slices.Sorted(maps.Keys(w.Stages)) {
		n := depth(id)
		for len(levels) <= n {
			levels = append(levels, nil)
		}
		levels[n] = append(levels[n], id)
	}
	return levels
}
func workflowStageOrder(w fleet.Workflow) []string { return slices.Concat(workflowLevels(w)...) }

type graphNode struct{ x, y int }
type graphGrid [][]uint8

func (g graphGrid) line(x, y, xx, yy int) {
	for x != xx || y != yy {
		nx, ny := x, y
		var a, b uint8
		switch {
		case xx > x:
			nx++
			a, b = 2, 8
		case xx < x:
			nx--
			a, b = 8, 2
		case yy > y:
			ny++
			a, b = 4, 1
		default:
			ny--
			a, b = 1, 4
		}
		g[y][x] |= a
		g[ny][nx] |= b
		x, y = nx, ny
	}
}

func workflowGraph(w fleet.Workflow, selected string, width, height int) string {
	if len(w.Stages) == 0 {
		return dimStyle.Render("Press a to add the first stage.")
	}
	levels := workflowLevels(w)
	peers := 1
	for _, row := range levels {
		peers = max(peers, len(row))
	}
	nodeWidth := min(24, max(13, (width-9)/min(peers, 3)-2))
	span := max(width, peers*(nodeWidth+2)+8)
	rows := len(levels)*5 - 1
	grid := make(graphGrid, rows)
	for i := range grid {
		grid[i] = make([]uint8, span)
	}
	nodes := map[string]graphNode{}
	for i, row := range levels {
		for j, id := range row {
			nodes[id] = graphNode{(span-(nodeWidth+2)*len(row))/2 + j*(nodeWidth+2) + nodeWidth/2, i * 5}
		}
	}
	for id, st := range w.Stages {
		at := nodes[id]
		for _, ref := range st.Inputs {
			src, ok := fleet.WorkflowSource(ref, "stages")
			if !ok {
				continue
			}
			from := nodes[src]
			if from.y >= at.y {
				continue
			}
			if at.y-from.y == 5 {
				grid.line(from.x, from.y+2, from.x, from.y+3)
				grid.line(from.x, from.y+3, at.x, from.y+3)
				grid.line(at.x, from.y+3, at.x, at.y)
			} else {
				grid.line(from.x, from.y+2, from.x, from.y+3)
				grid.line(from.x, from.y+3, 1, from.y+3)
				grid.line(1, from.y+3, 1, at.y-1)
				grid.line(1, at.y-1, at.x, at.y-1)
				grid.line(at.x, at.y-1, at.x, at.y)
			}
		}
		for _, route := range st.Routes {
			if target, ok := nodes[route.ReturnTo]; ok && target.y < at.y {
				right := span - 2
				grid.line(at.x+nodeWidth/2, at.y+1, right, at.y+1)
				grid.line(right, at.y+1, right, target.y+1)
				grid.line(right, target.y+1, target.x+nodeWidth/2, target.y+1)
			}
		}
	}
	char := []rune(" │─└││┌├─┘─┴┐┤┬┼")
	// Paint the node labels over the wire grid, retaining cell widths for Unicode.
	lines := make([]string, rows)
	for y, row := range grid {
		plain := make([]rune, span)
		for x, mask := range row {
			plain[x] = char[mask]
		}
		var b strings.Builder
		start := 0
		for _, id := range levels[min(y/5, len(levels)-1)] {
			n := nodes[id]
			if y < n.y || y > n.y+2 {
				continue
			}
			left := n.x - nodeWidth/2
			label := id
			style := sessionStyle
			if id == selected {
				style = selectedStyle
				label = "› " + label
			}
			if y == n.y {
				label = "╭" + strings.Repeat("─", nodeWidth-2) + "╮"
			} else if y == n.y+2 {
				label = "╰" + strings.Repeat("─", nodeWidth-2) + "╯"
			} else {
				label = "│" + lipgloss.PlaceHorizontal(nodeWidth-2, lipgloss.Center, ansi.Truncate(label, nodeWidth-2, "…")) + "│"
			}
			b.WriteString(dimStyle.Render(string(plain[start:left])))
			b.WriteString(style.Render(label))
			start = left + nodeWidth
		}
		b.WriteString(dimStyle.Render(string(plain[start:])))
		lines[y] = b.String()
	}
	n := nodes[selected]
	top := max(0, min(n.y-height/2, rows-height))
	offset := max(0, min(n.x-width/2, span-width))
	for i := range lines {
		lines[i] = ansi.Cut(lines[i], offset, offset+width)
	}
	return strings.Join(lines[top:min(rows, top+height)], "\n")
}

func (p *fleetPage) viewWorkflowEditor(m *model) string {
	e := &p.workflowEditor
	left := min(38, max(20, m.width/3))
	right := max(10, m.width-left-4)
	height := max(8, m.height-2)
	nav := *m
	nav.width = left
	nav.message = ""
	navText := p.viewFleetList(&nav)
	header := dialogTitle.Render("Workflow  /  " + e.draft.Name)
	if e.dirty {
		header += "  " + dimStyle.Render("unsaved")
	}
	var detail []string
	if st, ok := e.draft.Stages[e.selected]; ok {
		label := e.selected + "  ·  " + st.Agent
		if e.selected == e.draft.EntryStage {
			label += "  ·  entry stage"
		}
		detail = append(detail, sessionStyle.Render(label))
		for _, k := range slices.Sorted(maps.Keys(st.Inputs)) {
			detail = append(detail, k+" ← "+st.Inputs[k])
		}
		for _, k := range slices.Sorted(maps.Keys(st.ReturnInputs)) {
			detail = append(detail, "↶ "+k+" ← "+st.ReturnInputs[k])
		}
		if st.SwitchOn != "" {
			detail = append(detail, sessionStyle.Render("Switch  "+st.SwitchOn))
		}
		for _, k := range slices.Sorted(maps.Keys(st.Routes)) {
			r := st.Routes[k]
			if r.ReturnTo != "" {
				detail = append(detail, fmt.Sprintf("%s ↶ %s  ·  max %d → %s", k, r.ReturnTo, r.MaxReturns, r.OnLimit))
			} else {
				detail = append(detail, k+" → "+r.Finish)
			}
		}
	}
	footer := dimStyle.Render(wrapToWidth("↑↓ stage   a add   c connect   i event   b previous   r return   f finish   x unlink   g agent   e entry   d remove   H runs   s save   esc close", right))
	if e.op != "" {
		field := e.fields[len(e.values)]
		detail = []string{dialogLabel.Render(field.label)}
		if field.choices == nil {
			e.input.Width = max(8, right-4)
			detail = append(detail, e.input.View())
		} else {
			start := max(0, min(e.choice-2, len(field.choices)-5))
			for i := start; i < min(start+5, len(field.choices)); i++ {
				s := "  " + field.choices[i]
				if i == e.choice {
					s = selectedStyle.Render("› " + field.choices[i])
				}
				detail = append(detail, s)
			}
		}
		footer = dimStyle.Render("enter next   esc cancel")
	}
	if e.message != "" {
		detail = append(detail, messageStyle.Render(wrapToWidth(e.message, right)))
	}
	details := strings.Join(detail, "\n")
	graphHeight := max(2, height-4-lipgloss.Height(footer)-lipgloss.Height(details))
	graph := workflowGraph(e.draft, e.selected, right, graphHeight)
	body := header + "\n\n" + lipgloss.NewStyle().Height(graphHeight).Render(graph) + "\n" + details + "\n\n" + footer
	if e.history.open {
		body = e.history.view(right, height)
	}
	panel := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(activeTheme.Border).Padding(0, 1).Width(right + 2).Height(height).MaxWidth(m.width - left).MaxHeight(m.height).Render(body)
	return lipgloss.JoinHorizontal(lipgloss.Top, lipgloss.NewStyle().Width(left).MaxWidth(left).MaxHeight(m.height).Render(navText), panel)
}
