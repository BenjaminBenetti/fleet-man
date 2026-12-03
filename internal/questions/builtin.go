package questions

import "github.com/BenjaminBenetti/fleet-man/internal/claudequestion"

// Builtin is the single composition point for supported question sources.
// Agents with only a run-state detector need no entry here.
func Builtin() Registry {
	return NewRegistry(claudequestion.Source{})
}
