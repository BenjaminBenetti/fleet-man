package server

import (
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/agentdetect"
	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/questions"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
)

// agentTracker is the server-side relocation of the TUI's ActivityTracker: the
// strategy-agnostic owner of agent run-state across tracked containers. It is
// mutated only on the hub loop (single-threaded), so it needs no internal
// locking. The stateful per-container Detectors (frame-diff history, claude-hook
// reads) live here across passes: forgetHistory drops them, with the derived
// states, when activity polling resumes after a gap, and a version-restart starts
// them over. Seed-on-first-capture (in the detectors) avoids a misleading flip
// either way.
//
// This is a near-verbatim port of internal/tui/activity.go (which the TUI keeps
// until Step 7 deletes it, once the server owns the live read path).
type agentTracker struct {
	sources     questions.Registry
	askingTools map[string]state.AgentTool
	states      map[string]agentdetect.State
	tools       map[string]state.AgentTool
	detectors   map[string]agentdetect.Detector
	// failures counts each container's failed captures in a row.
	failures map[string]int
}

// unknownAfter is how many failed captures in a row (one per activity pass,
// statsActivityInterval apart: about 15s) make a container's agent state
// StateUnknown instead of the last one seen.
const unknownAfter = 5

func newAgentTracker() *agentTracker {
	return newAgentTrackerWithQuestionSources(questions.Builtin())
}

func newAgentTrackerWithQuestionSources(sources questions.Registry) *agentTracker {
	return &agentTracker{
		sources:   sources,
		states:    make(map[string]agentdetect.State),
		tools:     make(map[string]state.AgentTool),
		detectors: make(map[string]agentdetect.Detector),
		failures:  make(map[string]int),
	}
}

// State returns the derived agent state for a container (zero value
// StateNotRunning for unknown containers).
func (t *agentTracker) State(containerID string) agentdetect.State {
	return t.states[containerID]
}

// Tool returns the detected agent tool for a container, or "" when none has been
// observed.
func (t *agentTracker) Tool(containerID string) state.AgentTool {
	if tool := t.askingTools[containerID]; tool != "" {
		return tool
	}
	return t.tools[containerID]
}

// Update processes new captures and probe results to derive agent states and
// tool identifications. An OK=false capture preserves the previous state (no
// flicker on a transient exec failure) until unknownAfter of them in a row
// make it StateUnknown and discard the detector, so the next good capture
// seeds a fresh one; an explicit empty probe drops the agent to NotRunning and
// discards the detector. Containers absent from expectedIDs are dropped.
func (t *agentTracker) Update(
	captures map[string]backend.AllSessions,
	probes map[string]string,
	expectedIDs []string,
	now time.Time,
) {
	newStates := make(map[string]agentdetect.State, len(expectedIDs))
	newTools := make(map[string]state.AgentTool, len(expectedIDs))
	newDetectors := make(map[string]agentdetect.Detector, len(expectedIDs))
	newFailures := make(map[string]int, len(expectedIDs))
	asking := make(map[string]state.AgentTool)

	for _, id := range expectedIDs {
		capture, captured := captures[id]
		if !captured || !capture.OK {
			if tool, ok := t.tools[id]; ok {
				newTools[id] = tool
			}
			newFailures[id] = t.failures[id] + 1
			if newFailures[id] >= unknownAfter {
				newStates[id] = agentdetect.StateUnknown
				continue
			}
			if tool := t.askingTools[id]; tool != "" {
				asking[id] = tool
			}
			if prev, ok := t.states[id]; ok {
				newStates[id] = prev
			}
			if existing, ok := t.detectors[id]; ok {
				newDetectors[id] = existing
			}
			continue
		}

		if t.applyProbe(id, probes, newTools) {
			newStates[id] = agentdetect.StateNotRunning
		} else {
			detector := t.detectorFor(id, newTools[id])
			newDetectors[id] = detector
			newStates[id] = detector.Detect(capture, now)
		}
		// Preserve the regular detector's history while a concurrent agent
		// terminal needs an answer, even when the probe picked another tool.
		if owner := t.sources.FirstActive(capture.ExtraFiles); owner != "" {
			asking[id] = state.AgentTool(owner)
			newStates[id] = agentdetect.StateWaitingForUser
		}
	}

	t.askingTools = asking
	t.states = newStates
	t.tools = newTools
	t.detectors = newDetectors
	t.failures = newFailures
}

func (t *agentTracker) applyProbe(
	containerID string,
	probes map[string]string,
	newTools map[string]state.AgentTool,
) bool {
	if probes == nil {
		if tool, ok := t.tools[containerID]; ok {
			newTools[containerID] = tool
		}
		return false
	}
	probeTool, probed := probes[containerID]
	if !probed {
		if tool, ok := t.tools[containerID]; ok {
			newTools[containerID] = tool
		}
		return false
	}
	if probeTool == "" {
		return true
	}
	newTools[containerID] = state.AgentTool(probeTool)
	return false
}

// forgetHistory drops every detector's history and the states derived before.
// The hub calls it when the activity polling resumes after a gap: the
// frame-diff detectors would otherwise compare the first fresh capture with a
// screen from before the gap, and read an agent idle the whole time (on a
// screen that redrew meanwhile) as working for a while, then as "just
// stopped"; and a failed first capture would carry a pre-gap state forward the
// same way. A fresh detector seeds on its first capture instead (StateWaiting),
// and a failed one reads NotRunning for that pass. The failed-capture counts
// start over too: captures made before the gap say nothing about now. The
// tools are kept.
func (t *agentTracker) forgetHistory() {
	t.askingTools = nil
	t.detectors = make(map[string]agentdetect.Detector)
	t.states = make(map[string]agentdetect.State)
	t.failures = make(map[string]int)
}

func (t *agentTracker) detectorFor(containerID string, tool state.AgentTool) agentdetect.Detector {
	if existing, ok := t.detectors[containerID]; ok && t.tools[containerID] == tool {
		return existing
	}
	return agentdetect.NewDetector(tool)
}
