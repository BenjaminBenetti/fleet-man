package tui

import (
	"image"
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

// startBorder is the bottom border of a start stage's node, width cells wide. It
// names the workflow the stage starts, after ⇄ if it waits for it and
// after ✗ if the fleet does not have it.
func startBorder(target string, waits, missing bool, width int) string {
	mark := "→ "
	if waits {
		mark = "⇄ "
	}
	if missing {
		mark = "✗ "
	}
	name := ansi.Truncate(mark+workflowInline.Replace(target), width-6, "…")
	return "╰─ " + name + " " + strings.Repeat("─", width-5-ansi.StringWidth(name)) + "╯"
}

// drawGraph draws the draft. workflows are the fleet's.
func (e *workflowEditor) drawGraph(panel *workflowPanel, height int, workflows []fleet.Workflow) {
	if height <= 0 {
		return
	}
	y0 := len(panel.lines)
	width := panel.width
	w, selected := e.draft, e.selected
	if len(w.Stages) == 0 {
		panel.line(dimStyle.Render("Choose + Stage to start the workflow."))
		return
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
		var back []string
		for _, route := range st.Routes {
			back = append(back, route.ReturnTo)
		}
		if st.Back != nil {
			back = append(back, st.Back.To)
		}
		for _, to := range back {
			if target, ok := nodes[to]; ok && target.y < at.y {
				right := span - 2
				grid.line(at.x+nodeWidth/2, at.y+1, right, at.y+1)
				grid.line(right, at.y+1, right, target.y+1)
				grid.line(right, target.y+1, target.x+nodeWidth/2, target.y+1)
			}
		}
	}
	char := []rune(" │─└││┌├─┘─┴┐┤┬┼")
	// Paint the node labels over the wire grid, retaining cell widths for Unicode.
	n := nodes[selected]
	top := max(0, min(n.y-height/2, rows-height))
	offset := max(0, min(n.x-width/2, span-width))
	viewport := image.Rect(offset, top, offset+width, top+height)
	// Draw a temporary elbow from the grabbed port to the pointer. Node
	// labels are painted over the wire, just as for persisted connections.
	if from, ok := nodes[e.wireFrom]; ok && e.dragging {
		to := e.wireCursor.Sub(panel.origin).Add(image.Pt(offset, top-y0))
		if to.In(viewport) && to.X < span && to.Y < rows {
			x, y := from.x-nodeWidth/2+nodeWidth-2, from.y+1
			grid.line(x, y, to.X, y)
			grid.line(to.X, y, to.X, to.Y)
		}
	}
	for id, node := range nodes {
		x := node.x - nodeWidth/2
		rect := image.Rect(x, node.y, x+nodeWidth, node.y+3)
		panel.hit(rect.Intersect(viewport).Add(image.Pt(-offset, y0-top)), "stage", id, 0)
		port := image.Rect(x+nodeWidth-4, node.y+1, x+nodeWidth-1, node.y+2)
		panel.hit(port.Intersect(viewport).Add(image.Pt(-offset, y0-top)), "port", id, 0)
	}
	for y := top; y < min(rows, top+height); y++ {
		row := grid[y]
		plain := make([]rune, span)
		for x, mask := range row {
			plain[x] = char[mask]
		}
		var b strings.Builder
		painted := 0
		for _, id := range levels[min(y/5, len(levels)-1)] {
			n := nodes[id]
			if y < n.y || y > n.y+2 {
				continue
			}
			left := n.x - nodeWidth/2
			label := id
			style := sessionStyle
			if w.Stages[id].SwitchOn != "" {
				label = "◇ " + label
			}
			if w.Stages[id].Notify != nil {
				label = "✉ " + label
			}
			start := w.Stages[id].Start
			if start != nil {
				label = "▶ " + label
			}
			if id == selected || id == e.wireFrom || id == e.wireHover {
				style = selectedStyle
				label = "› " + label
			}
			if y == n.y {
				label = "╭" + strings.Repeat("─", nodeWidth-2) + "╮"
				for _, ref := range w.Stages[id].Inputs {
					if _, forward := fleet.WorkflowSource(ref, "stages"); forward {
						label = "╭" + strings.Repeat("─", nodeWidth/2-1) + "▼" + strings.Repeat("─", nodeWidth-nodeWidth/2-2) + "╮"
						break
					}
				}
			} else if y == n.y+2 && start != nil {
				label = startBorder(start.Workflow, start.Wait, !slices.Contains(e.startTargets(workflows), start.Workflow), nodeWidth)
			} else if y == n.y+2 {
				label = "╰" + strings.Repeat("─", nodeWidth-2) + "╯"
			} else {
				label = "│" + lipgloss.PlaceHorizontal(nodeWidth-5, lipgloss.Center, ansi.Truncate(label, nodeWidth-5, "…")) + "[+]│"
			}
			b.WriteString(dimStyle.Render(string(plain[painted:left])))
			b.WriteString(style.Render(label))
			painted = left + nodeWidth
		}
		b.WriteString(dimStyle.Render(string(plain[painted:])))
		panel.line(ansi.Cut(b.String(), offset, offset+width))
	}
}
