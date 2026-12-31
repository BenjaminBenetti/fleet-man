package tui

import (
	"fmt"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	tea "github.com/charmbracelet/bubbletea"
)

// openCreateSessionDialog always starts on Terminal with no preset. Probe
// desktop capabilities only when the user first switches to Desktop.
func (fleetPage *fleetPage) openCreateSessionDialog(m *model, fleetName string, instance *fleet.Instance) tea.Cmd {
	fleetPage.mode = viewCreateSession
	fleetPage.dlg.fleet = fleetName
	fleetPage.dlg.inst = instance.Name
	fleetPage.newSession = createSessionState{presetIdx: -1}
	if f, ok := m.st.Fleets[fleetName]; ok {
		fleetPage.newSession.presets = f.Settings.LayoutPresets
	}
	fleetPage.textInput.SetValue("")
	fleetPage.textInput.Placeholder = "session-name (or empty for auto)"
	fleetPage.textInput.CharLimit = 64
	return fleetPage.activateTextInput()
}

// cyclePresetTemplate steps the new-session dialog's template selection:
// -1 (none) → preset 0 → … → preset N-1 → back to none, mirroring how the
// add-instance dialog Tab-cycles backends.
func (fleetPage *fleetPage) cyclePresetTemplate(direction int) {
	n := len(fleetPage.newSession.presets)
	if n == 0 {
		return
	}
	// Shift the -1..n-1 range to 0..n and cycle modulo n+1.
	fleetPage.newSession.presetIdx = (fleetPage.newSession.presetIdx+1+direction+n+1)%(n+1) - 1
}

func (fleetPage *fleetPage) updateCreateSession(m *model, msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case desktopOptionsMsg:
		// The user may have closed the dialog and opened another one,
		// including on the very same instance, while the probe ran.
		if msg.target == fleetPage.newSession.options {
			msg.target.apply(msg.reply, msg.err)
		}
	case tea.KeyMsg:
		// Type and template/environment shortcuts work during text entry.
		// Switching back to Terminal keeps the user's template selection.
		s := &fleetPage.newSession
		switch msg.String() {
		case "ctrl+t":
			s.desktop = !s.desktop
			if s.desktop && (s.options == nil || s.options.problem != "") {
				return fleetPage.loadDesktopOptions()
			}
			return nil
		case "tab", "shift+tab":
			step := 1
			if msg.String() == "shift+tab" {
				step = -1
			}
			if s.desktop {
				s.options.cycle(step)
			} else {
				fleetPage.cyclePresetTemplate(step)
			}
			return nil
		}

		if fleetPage.dlg.fieldActive {
			switch msg.String() {
			case "enter":
				return fleetPage.saveCreateSession(m)
			case "esc":
				fleetPage.deactivateTextInput()
				return nil
			case "ctrl+c":
				return fleetPage.cancelTextDialog(m)
			}
			var cmd tea.Cmd
			fleetPage.textInput, cmd = fleetPage.textInput.Update(msg)
			return cmd
		}

		switch msg.String() {
		case "enter":
			return fleetPage.activateTextInput()
		case " ":
			return fleetPage.activateTextInput()
		case "esc", "q", "Q", "ctrl+c":
			return fleetPage.cancelTextDialog(m)
		}
		if isDialogTextKey(msg) {
			return fleetPage.activateTextInputWithMsg(msg)
		}
	}

	return nil
}

func (fleetPage *fleetPage) saveCreateSession(m *model) tea.Cmd {
	name := strings.TrimSpace(fleetPage.textInput.Value())
	ref := InstanceRef{Fleet: fleetPage.dlg.fleet, Instance: fleetPage.dlg.inst}
	if fleetPage.newSession.desktop {
		options := fleetPage.newSession.options
		if options.problem != "" {
			return fleetPage.loadDesktopOptions()
		}
		env := options.current()
		if env == nil || env.GetUnavailableReason() != "" || fleetPage.desktopNameProblem(m, "") != "" {
			return nil
		}
		fleetPage.mode = viewNormal
		fleetPage.blurDialogFields()
		// 'a' also works on a collapsed instance. Reveal its sessions now,
		// without moving the user's selection when a long install finishes.
		if !m.sessionStore.IsExpanded(ref) {
			m.sessionStore.SetExpanded(ref, true)
			ensureSessionsLoaded(m, ref)
			fleetPage.buildRows(m)
		}
		return m.createDesktop(ref, env, name)
	}

	// Resolve the Tab-selected template (if any) up front so an empty name can
	// default to the template's name rather than the generic "session-N".
	var preset *fleet.LayoutPreset
	if fleetPage.newSession.presetIdx >= 0 && fleetPage.newSession.presetIdx < len(fleetPage.newSession.presets) {
		preset = &fleetPage.newSession.presets[fleetPage.newSession.presetIdx]
	}

	if name == "" {
		if preset != nil {
			name = preset.Name // default to the template's name
		} else {
			name = nextSessionName(m.sessionStore.Sessions(ref))
		}
	}
	name = SanitizeSessionName(name)

	f, ok := m.st.Fleets[fleetPage.dlg.fleet]
	if !ok {
		fleetPage.mode = viewNormal
		fleetPage.blurDialogFields()
		return nil
	}
	instance, err := f.GetInstance(fleetPage.dlg.inst)
	if err != nil {
		fleetPage.mode = viewNormal
		fleetPage.blurDialogFields()
		return nil
	}

	sanitized := SanitizeSessionName(instance.Name)
	fullName := GroupSessionName(sanitized, name)

	// A template was Tab-selected: mint the whole group — one session per
	// pane, the resolved name as the group ID — and run each pane's command.
	if preset != nil {
		// Keep the readable preset/typed name as the group id when it's free,
		// else fall back to a fresh random id. A preset-derived root name
		// re-collides forever on new-session once that group exists — the
		// reported "stuck, restart doesn't help" bug, since the session lives in
		// the container. Falling back to random (rather than auto-suffixing to
		// dev-2) avoids minting a sibling whose name a prefix-based group op would
		// match against "dev"; readable names for re-applies need boundary-aware
		// matching first — the deferred P1 prefix work. Load the runtime list so
		// the free check sees what's actually live.
		ensureSessionsLoaded(m, ref)
		groupID := groupIDFor(sanitized, name, m.sessionStore.Sessions(ref))
		fullName = GroupSessionName(sanitized, groupID)

		sessions := make([]string, 0, preset.PaneCount())
		sessions = append(sessions, fullName)
		for i := 1; i < preset.PaneCount(); i++ {
			sessions = append(sessions, NewGroupPaneSessionName(sanitized, groupID))
		}
		fleetPage.mode = viewNormal
		fleetPage.blurDialogFields()
		m.message = fmt.Sprintf("Creating session %s from %s...", groupID, preset.Name)
		return createSessionGroupFromPresetCmd(ref, groupID, sessions, *preset)
	}

	fleetPage.mode = viewNormal
	fleetPage.blurDialogFields()
	m.message = fmt.Sprintf("Creating session %s...", name)
	return createSessionCmd(ref, fullName)
}

// updateRenameSession handles the dialog for renaming a session.
func (fleetPage *fleetPage) updateRenameSession(m *model, msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		if fleetPage.dlg.fieldActive {
			switch msg.String() {
			case "enter":
				return fleetPage.saveRenameSession(m)
			case "esc":
				fleetPage.deactivateTextInput()
				return nil
			case "ctrl+c":
				return fleetPage.cancelTextDialog(m)
			}
			var cmd tea.Cmd
			fleetPage.textInput, cmd = fleetPage.textInput.Update(msg)
			return cmd
		}

		switch msg.String() {
		case "enter":
			return fleetPage.activateTextInput()
		case " ":
			return fleetPage.activateTextInput()
		case "esc", "q", "Q", "ctrl+c":
			return fleetPage.cancelTextDialog(m)
		}
		if isDialogTextKey(msg) {
			return fleetPage.activateTextInputWithMsg(msg)
		}
	}

	return nil
}

func (fleetPage *fleetPage) saveRenameSession(m *model) tea.Cmd {
	newName := strings.TrimSpace(fleetPage.textInput.Value())
	if id := fleetPage.dlg.desktopID; id != "" && fleetPage.desktopNameProblem(m, id) != "" {
		return nil
	}
	if newName == "" {
		m.message = "Name cannot be empty"
		fleetPage.mode = viewNormal
		fleetPage.blurDialogFields()
		return nil
	}
	ref := InstanceRef{Fleet: fleetPage.dlg.fleet, Instance: fleetPage.dlg.inst}

	f, ok := m.st.Fleets[fleetPage.dlg.fleet]
	if !ok {
		fleetPage.mode = viewNormal
		fleetPage.blurDialogFields()
		return nil
	}
	instance, err := f.GetInstance(fleetPage.dlg.inst)
	if err != nil {
		fleetPage.mode = viewNormal
		fleetPage.blurDialogFields()
		return nil
	}

	fleetPage.mode = viewNormal
	fleetPage.blurDialogFields()
	if id := fleetPage.dlg.desktopID; id != "" {
		return m.renameDesktop(ref, id, newName)
	}

	newName = SanitizeSessionName(newName)
	sanitized := SanitizeSessionName(instance.Name)
	oldName := fleetPage.dlg.session
	oldGID, isGrouped := parseGroupID(sanitized, oldName)
	if isGrouped {
		return renameGroupCmd(ref, sanitized, oldGID, newName)
	}
	return renameSessionCmd(ref, oldName, newName)
}

// createSessionState keeps the two kinds' selections independent. The
// terminal's preset index starts at -1 for a plain session.
type createSessionState struct {
	presets   []fleet.LayoutPreset
	presetIdx int
	desktop   bool
	options   *desktopOptions
}

func (fleetPage *fleetPage) renderCreateSessionDialog(m *model) string {
	var b strings.Builder
	b.WriteString("\n")
	hint := "[ctrl+t] Switch type"
	action := "Create (empty for auto-name)"
	body := fmt.Sprintf(
		"%s\n\n%s %s\n%s %s",
		dialogTitle.Render("New session"),
		dialogLabel.Render("Instance:"),
		fleetExpandedStyle.Render(fleetPage.dlg.fleet+"/"+fleetPage.dlg.inst),
		dialogLabel.Render("Name:    "),
		fleetPage.textInput.View(),
	)
	terminal, desktop := selectedStyle.Render("[ Terminal ]"), dimStyle.Render("  Desktop  ")
	if fleetPage.newSession.desktop {
		terminal, desktop = dimStyle.Render("  Terminal  "), selectedStyle.Render("[ Desktop ]")
	}
	body += fmt.Sprintf("\n%s %s %s", dialogLabel.Render("Type:    "), terminal, desktop)
	if fleetPage.newSession.desktop {
		opts := fleetPage.newSession.options
		body += "\n" + opts.view()
		action = ""
		if opts.problem != "" {
			action = "Retry"
		} else if env := opts.current(); env != nil {
			hint += "  [tab] Cycle desktop"
			if problem := fleetPage.desktopNameProblem(m, ""); problem != "" {
				body += "\n" + errorStyle.Render(problem)
			} else if env.GetUnavailableReason() == "" {
				action = "Create"
				if !env.GetInstalled() {
					action = "Install and create"
				}
			}
		}
	} else if len(fleetPage.newSession.presets) > 0 {
		// The terminal template cycles between none and the fleet's presets.
		var tmpl string
		if idx := fleetPage.newSession.presetIdx; idx >= 0 && idx < len(fleetPage.newSession.presets) {
			tmpl = selectedStyle.Render(fmt.Sprintf("[ %s ]", fleetPage.newSession.presets[idx].Name))
		} else {
			tmpl = dimStyle.Render("[ none ]")
		}
		body += fmt.Sprintf("\n%s %s", dialogLabel.Render("Template:"), tmpl)
		hint += "  [tab] Cycle template"
	}
	if fleetPage.newSession.desktop && fleetPage.dlg.fieldActive {
		if action != "" {
			hint += "\n[enter] " + action
		}
		hint += "\n[esc] Done editing  [ctrl+c] Cancel"
	} else {
		hint += "\n" + fleetPage.textDialogHint(action)
	}
	dialog := fmt.Sprintf("%s\n\n%s", body, dialogHint.Render(hint))
	b.WriteString(dialogBox.Render(dialog))
	b.WriteString("\n")

	return b.String()
}

func (fleetPage *fleetPage) renderRenameSessionDialog(m *model) string {
	var b strings.Builder
	b.WriteString("\n")
	title := "Rename session"
	hint := fleetPage.textDialogHint("Rename")
	if fleetPage.dlg.desktopID != "" {
		title = "Rename desktop"
		if problem := fleetPage.desktopNameProblem(m, fleetPage.dlg.desktopID); problem != "" {
			if fleetPage.dlg.fieldActive {
				hint = "[esc] Done editing  [ctrl+c] Cancel"
			}
			hint = problem + "\n" + hint
		}
	}
	dialog := fmt.Sprintf(
		"%s\n\n%s %s\n%s %s\n%s %s\n\n%s",
		dialogTitle.Render(title),
		dialogLabel.Render("Instance:"),
		fleetExpandedStyle.Render(fleetPage.dlg.fleet+"/"+fleetPage.dlg.inst),
		dialogLabel.Render("Current: "),
		sessionStyle.Render(fleetPage.dlg.session),
		dialogLabel.Render("New:     "),
		fleetPage.textInput.View(),
		dialogHint.Render(hint),
	)
	b.WriteString(dialogBox.Render(dialog))
	b.WriteString("\n")

	return b.String()
}
