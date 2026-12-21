package create

import (
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
)

// settingsForFleet looks up the named fleet's persisted settings, returning
// the zero value when state can't be loaded or the fleet isn't recorded yet.
// Every setting's zero value is its default (no limit, the default home), so
// missing state falls back to defaults rather than failing the stage.
func settingsForFleet(fleetName string) fleet.FleetSettings {
	st, err := state.Load()
	if err != nil {
		return fleet.FleetSettings{}
	}
	f, ok := st.Fleets[fleetName]
	if !ok || f == nil {
		return fleet.FleetSettings{}
	}
	return f.Settings
}

// homeDirForFleet is the fleet's HomeDir setting. Callers pass it straight to
// fleetlaunch.EnsureFleetRC, which substitutes its DefaultHomeDir when given
// empty.
func homeDirForFleet(fleetName string) string {
	return settingsForFleet(fleetName).HomeDir
}
