package server

import (
	"context"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/backend/devcontainer"
)

// ListAccelerators describes the daemon's Docker host, even if the client is
// on a different machine. Kubernetes resolves its own resources at deploy time.
func (s *service) ListAccelerators(ctx context.Context, _ *fleetgrpc.ListAcceleratorsRequest) (*fleetgrpc.ListAcceleratorsReply, error) {
	devices, reason := devcontainer.Accelerators(ctx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	reply := &fleetgrpc.ListAcceleratorsReply{UnavailableReason: reason}
	for _, d := range devices {
		reply.Devices = append(reply.Devices, &fleetgrpc.Accelerator{Id: d.ID, Name: d.Name})
	}
	return reply, nil
}
