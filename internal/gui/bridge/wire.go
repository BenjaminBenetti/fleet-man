// Package bridge is the Go half of the fleet GUI: a WebSocket server on the
// loopback interface that the Electron renderer drives. It relays FleetService
// RPCs as JSON (protojson), keeps the one Watch subscription, runs terminals,
// and does everything the TUI process does on the user's machine: opening
// browsers and editors, port forwards, the microphone and audio providers, the
// ssh-agent relay, delegated copies.
//
// BOUNDARY: client code, like internal/tui: it reaches the system through
// fleetgrpc only (depguard, .golangci.yml).
package bridge

import (
	"encoding/json"
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// The wire protocol, one WebSocket per renderer:
//
//   - text frames are JSON. The client sends {id, m, p} to call method m,
//     {id, in} to feed a running call, {id, cancel:true} to stop one. The
//     server answers {id, r} (a result), any number of {id, ev} then {id, end}
//     (a stream), or {id, e} (an error), and pushes {push, d} on its own.
//   - binary frames are a terminal's bytes: a big-endian uint32 call id, then
//     the payload, in both directions.

type clientFrame struct {
	ID     uint32          `json:"id"`
	Method string          `json:"m,omitempty"`
	Params json.RawMessage `json:"p,omitempty"`
	In     json.RawMessage `json:"in,omitempty"`
	Cancel bool            `json:"cancel,omitempty"`
}

type serverFrame struct {
	ID     uint32          `json:"id,omitempty"`
	Result json.RawMessage `json:"r,omitempty"`
	Event  json.RawMessage `json:"ev,omitempty"`
	End    bool            `json:"end,omitempty"`
	Error  *WireError      `json:"e,omitempty"`
	Push   string          `json:"push,omitempty"`
	Data   json.RawMessage `json:"d,omitempty"`
}

// WireError is an error as the renderer sees it: the gRPC code's name (or
// "Unknown"), the message without gRPC's own prefix, and any status details.
type WireError struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Details []json.RawMessage `json:"details,omitempty"`
}

var (
	marshaler   = protojson.MarshalOptions{EmitDefaultValues: true}
	unmarshaler = protojson.UnmarshalOptions{DiscardUnknown: true}
)

func toWireError(err error) *WireError {
	we := &WireError{Code: codes.Unknown.String(), Message: err.Error()}
	st, ok := status.FromError(err)
	if !ok {
		return we
	}
	we.Code = st.Code().String()
	// A wrapped status keeps the wrapping in Message; a bare one drops the
	// "rpc error: code = …" prefix.
	var bare interface{ GRPCStatus() *status.Status }
	if errors.As(err, &bare) && bare.GRPCStatus() != nil {
		if msg := bare.GRPCStatus().Message(); msg != "" {
			we.Message = msg
		}
	}
	for _, d := range st.Details() {
		m, ok := d.(proto.Message)
		if !ok {
			continue
		}
		body, err := marshaler.Marshal(m)
		if err != nil {
			continue
		}
		detail, err := json.Marshal(map[string]any{
			"type":  string(m.ProtoReflect().Descriptor().Name()),
			"value": json.RawMessage(body),
		})
		if err == nil {
			we.Details = append(we.Details, detail)
		}
	}
	return we
}

// marshalAny is JSON for a result or event: protojson for a proto message,
// encoding/json for everything else.
func marshalAny(v any) (json.RawMessage, error) {
	switch v := v.(type) {
	case nil:
		return json.RawMessage("null"), nil
	case json.RawMessage:
		return v, nil
	case proto.Message:
		return marshaler.Marshal(v)
	default:
		return json.Marshal(v)
	}
}
