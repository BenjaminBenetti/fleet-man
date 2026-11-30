package protoconv

import (
	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
)

func WorkflowsToProto(in []fleet.Workflow) []*fleetgrpc.Workflow {
	var out []*fleetgrpc.Workflow
	for _, w := range in {
		p := &fleetgrpc.Workflow{Name: w.Name, EntryStage: w.EntryStage, Stages: map[string]*fleetgrpc.WorkflowStage{}}
		for id, s := range w.Stages {
			st := &fleetgrpc.WorkflowStage{Agent: s.Agent, Inputs: s.Inputs, ReturnInputs: s.ReturnInputs, SwitchOn: s.SwitchOn}
			for k, r := range s.Routes {
				if st.Routes == nil {
					st.Routes = map[string]*fleetgrpc.WorkflowRoute{}
				}
				st.Routes[k] = &fleetgrpc.WorkflowRoute{Finish: r.Finish, ReturnTo: r.ReturnTo, MaxReturns: int32(r.MaxReturns), OnLimit: r.OnLimit}
			}
			p.Stages[id] = st
		}
		out = append(out, p)
	}
	return out
}

func WorkflowsFromProto(in []*fleetgrpc.Workflow) []fleet.Workflow {
	var out []fleet.Workflow
	for _, p := range in {
		w := fleet.Workflow{Name: p.GetName(), EntryStage: p.GetEntryStage(), Stages: map[string]fleet.WorkflowStage{}}
		for id, st := range p.GetStages() {
			s := fleet.WorkflowStage{Agent: st.GetAgent(), Inputs: st.GetInputs(), ReturnInputs: st.GetReturnInputs(), SwitchOn: st.GetSwitchOn()}
			for k, r := range st.GetRoutes() {
				if s.Routes == nil {
					s.Routes = map[string]fleet.WorkflowRoute{}
				}
				s.Routes[k] = fleet.WorkflowRoute{Finish: r.GetFinish(), ReturnTo: r.GetReturnTo(), MaxReturns: fleet.ReturnLimit(r.GetMaxReturns()), OnLimit: r.GetOnLimit()}
			}
			w.Stages[id] = s
		}
		out = append(out, w)
	}
	return out
}
