package fleetclient

import (
	"bytes"
	"context"
	"io"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

// ReadWorkflowRun collects the chunks of one consistent run snapshot.
func ReadWorkflowRun(ctx context.Context, svc fleetgrpc.FleetServiceClient, req *fleetgrpc.GetWorkflowRunRequest) ([]byte, error) {
	stream, err := svc.GetWorkflowRun(ctx, req)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	for {
		chunk, err := stream.Recv()
		if err == io.EOF {
			return b.Bytes(), nil
		}
		if err != nil {
			return nil, err
		}
		b.Write(chunk.GetRunJson())
	}
}
