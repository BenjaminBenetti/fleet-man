package bridge

import (
	"context"
	"fmt"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/deps"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/inspector"
	devcontainercheck "github.com/BenjaminBenetti/fleet-man/internal/inspector/check/devcontainer"
	homedircheck "github.com/BenjaminBenetti/fleet-man/internal/inspector/check/homedir"
	"github.com/BenjaminBenetti/fleet-man/internal/protoconv"
	"google.golang.org/protobuf/proto"
)

// legacyReply answers, from this machine, an RPC that a daemon older than this
// client does not have. It is nil for an RPC without such an answer.
func (b *Bridge) legacyReply(ctx context.Context, req proto.Message) (proto.Message, error) {
	switch req := req.(type) {
	case *fleetgrpc.ListDeployTargetsRequest:
		template := fleet.IsTemplateRemote(fleetNamed(b.link.lastState(), req.GetFleet()).GetRemote())
		cfg, _ := b.svc.currentConfig(ctx)
		return legacyDeployTargets(template, cfg), nil
	case *fleetgrpc.InspectRepoRequest:
		return inspectHere(req)
	}
	return nil, nil
}

// legacyDeployTargets judges the targets by this machine's PATH.
func legacyDeployTargets(template bool, cfg *fleetgrpc.Config) *fleetgrpc.ListDeployTargetsReply {
	found := map[string]bool{}
	for _, t := range deps.CheckTools() {
		found[t.Binary] = t.Found
	}
	var options []fleet.DeployTargetOption
	for _, target := range fleet.DeployTargets() {
		if template && !target.CopiesTemplates() {
			continue
		}
		o := fleet.DeployTargetOption{Target: target, Available: true}
		if tool := target.Tool(); tool != "" && !found[tool] {
			o.Available, o.Reason = false, fmt.Sprintf("%s CLI not found", tool)
		}
		options = append(options, o)
	}
	return &fleetgrpc.ListDeployTargetsReply{
		Targets:       protoconv.DeployTargetOptionsToProto(options),
		DefaultTarget: protoconv.DeployTargetToProto(fleet.DeployTarget{Backend: protoconv.BackendFromProto(cfg.GetDefaultBackend())}),
	}
}

func inspectHere(req *fleetgrpc.InspectRepoRequest) (proto.Message, error) {
	repo, err := inspector.Open(req.GetRemoteUrl(), req.GetBranch())
	if err != nil {
		return nil, err
	}
	defer repo.Close()
	out := &fleetgrpc.InspectRepoReply{}
	if out.HasDevcontainer, err = devcontainercheck.Present(repo); err != nil {
		return nil, err
	}
	if req.GetDetectHomeDir() {
		if out.HomeDir, err = homedircheck.Detect(repo); err != nil {
			return nil, err
		}
	}
	return out, nil
}
