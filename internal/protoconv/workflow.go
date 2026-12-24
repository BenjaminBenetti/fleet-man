package protoconv

import (
	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
)

func WorkflowsToProto(in []fleet.Workflow) []*fleetgrpc.Workflow {
	var out []*fleetgrpc.Workflow
	for _, w := range in {
		p := &fleetgrpc.Workflow{Name: w.Name, EntryStage: w.EntryStage, Stages: map[string]*fleetgrpc.WorkflowStage{}, InstancePerStage: w.InstancePerStage, MemoryLimitGb: w.MemoryLimitGB, StageTimeoutMinutes: int32(w.StageTimeoutMinutes), Returns: w.Returns}
		for id, s := range w.Stages {
			st := &fleetgrpc.WorkflowStage{Agent: s.Agent, Prompt: s.Prompt, Inputs: s.Inputs, ReturnInputs: s.ReturnInputs, SwitchOn: s.SwitchOn}
			if b := s.Back; b != nil {
				st.Back = &fleetgrpc.WorkflowBack{To: b.To, MaxReturns: int32(b.MaxReturns), OnLimit: b.OnLimit}
			}
			if s.Notify != nil {
				st.Notify = &fleetgrpc.WorkflowNotify{Message: s.Notify.Message}
			}
			if s.Start != nil {
				st.Start = &fleetgrpc.WorkflowStart{Workflow: s.Start.Workflow, Wait: s.Start.Wait}
			}
			for k, r := range s.Routes {
				if st.Routes == nil {
					st.Routes = map[string]*fleetgrpc.WorkflowRoute{}
				}
				st.Routes[k] = &fleetgrpc.WorkflowRoute{Finish: r.Finish, ReturnTo: r.ReturnTo, MaxReturns: int32(r.MaxReturns), OnLimit: r.OnLimit}
			}
			p.Stages[id] = st
		}
		for id, d := range w.Decisions {
			if p.Decisions == nil {
				p.Decisions = map[string]*fleetgrpc.WorkflowDecision{}
			}
			pd := &fleetgrpc.WorkflowDecision{From: d.From, Field: d.Field, Cases: map[string]*fleetgrpc.WorkflowCase{}}
			for v, c := range d.Cases {
				pd.Cases[v] = &fleetgrpc.WorkflowCase{Meaning: c.Meaning, To: c.To, Finish: c.Finish, ReturnTo: c.ReturnTo, MaxReturns: int32(c.MaxReturns), OnLimit: c.OnLimit}
			}
			p.Decisions[id] = pd
		}
		out = append(out, p)
	}
	return out
}

func WorkflowsFromProto(in []*fleetgrpc.Workflow) []fleet.Workflow {
	var out []fleet.Workflow
	for _, p := range in {
		w := fleet.Workflow{Name: p.GetName(), EntryStage: p.GetEntryStage(), Stages: map[string]fleet.WorkflowStage{}, InstancePerStage: p.GetInstancePerStage(), MemoryLimitGB: p.GetMemoryLimitGb(), StageTimeoutMinutes: int(p.GetStageTimeoutMinutes()), Returns: p.GetReturns()}
		for id, st := range p.GetStages() {
			s := fleet.WorkflowStage{Agent: st.GetAgent(), Prompt: st.GetPrompt(), Inputs: st.GetInputs(), ReturnInputs: st.GetReturnInputs(), SwitchOn: st.GetSwitchOn()}
			if b := st.GetBack(); b != nil {
				s.Back = &fleet.WorkflowBack{To: b.GetTo(), MaxReturns: fleet.ReturnLimit(b.GetMaxReturns()), OnLimit: b.GetOnLimit()}
			}
			if n := st.GetNotify(); n != nil {
				s.Notify = &fleet.WorkflowNotify{Message: n.GetMessage()}
			}
			if start := st.GetStart(); start != nil {
				s.Start = &fleet.WorkflowStart{Workflow: start.GetWorkflow(), Wait: start.GetWait()}
			}
			for k, r := range st.GetRoutes() {
				if s.Routes == nil {
					s.Routes = map[string]fleet.WorkflowRoute{}
				}
				s.Routes[k] = fleet.WorkflowRoute{Finish: r.GetFinish(), ReturnTo: r.GetReturnTo(), MaxReturns: fleet.ReturnLimit(r.GetMaxReturns()), OnLimit: r.GetOnLimit()}
			}
			w.Stages[id] = s
		}
		for id, pd := range p.GetDecisions() {
			if w.Decisions == nil {
				w.Decisions = map[string]fleet.WorkflowDecision{}
			}
			d := fleet.WorkflowDecision{From: pd.GetFrom(), Field: pd.GetField(), Cases: map[string]fleet.WorkflowCase{}}
			for v, c := range pd.GetCases() {
				d.Cases[v] = fleet.WorkflowCase{Meaning: c.GetMeaning(), To: c.GetTo(), Finish: c.GetFinish(), ReturnTo: c.GetReturnTo(), MaxReturns: fleet.ReturnLimit(c.GetMaxReturns()), OnLimit: c.GetOnLimit()}
			}
			w.Decisions[id] = d
		}
		out = append(out, w)
	}
	return out
}
