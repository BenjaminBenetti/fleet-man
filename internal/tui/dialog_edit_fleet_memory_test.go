package tui

import (
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
	tea "github.com/charmbracelet/bubbletea"
)

// openMemoryLimitRow opens the edit-fleet dialog on a fleet with the given
// limit and starts editing its Memory limit row.
func openMemoryLimitRow(t *testing.T, gb float64) (*fleetPage, *model, *fleet.Fleet) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	stubFleetSettingsSave(t)

	f := &fleet.Fleet{Name: "alpha", Settings: fleet.FleetSettings{InstanceMemoryLimitGB: gb}}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	m := &model{st: &state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}}, fleetPage: fp}

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	for guard := 0; fp.dlg.row != editFleetRowMemoryLimit; guard++ {
		if guard > 30 {
			t.Fatal("never reached the Memory limit row")
		}
		fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyDown})
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !fp.dlg.fieldActive {
		t.Fatal("expected the memory limit field to be active after enter")
	}
	return fp, m, f
}

// TestEditFleetSavesMemoryLimit checks the TUI's Memory limit row saves the
// same setting the GUI's does (GUI parity), and that clearing it saves "no
// limit" rather than leaving the old cap in place.
func TestEditFleetSavesMemoryLimit(t *testing.T) {
	// Arrange
	fp, m, f := openMemoryLimitRow(t, 0)

	// Act
	fp.memoryLimitInput.SetValue("12.5")
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter})

	// Assert
	if f.Settings.InstanceMemoryLimitGB != 12.5 {
		t.Fatalf("InstanceMemoryLimitGB = %g, want 12.5 saved on commit", f.Settings.InstanceMemoryLimitGB)
	}

	// Act: clear it again.
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter})
	fp.memoryLimitInput.SetValue("")
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter})

	// Assert
	if f.Settings.InstanceMemoryLimitGB != 0 {
		t.Fatalf("InstanceMemoryLimitGB = %g after clearing, want 0 (no limit)", f.Settings.InstanceMemoryLimitGB)
	}
}

// TestEditFleetRefusesBadMemoryLimit checks a value the server would refuse is
// refused in the dialog, with the saved limit kept and the input put back, so
// a typo never silently removes a cap.
func TestEditFleetRefusesBadMemoryLimit(t *testing.T) {
	// Arrange
	fp, m, f := openMemoryLimitRow(t, 8)

	// Act
	fp.memoryLimitInput.SetValue("lots")
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter})

	// Assert
	if f.Settings.InstanceMemoryLimitGB != 8 {
		t.Fatalf("InstanceMemoryLimitGB = %g, want the saved 8 kept after a bad value", f.Settings.InstanceMemoryLimitGB)
	}
	if got := fp.memoryLimitInput.Value(); got != "8" {
		t.Fatalf("input = %q after a refused value, want the saved %q back", got, "8")
	}
	if m.message == "" {
		t.Fatal("a refused value should say why")
	}
}
