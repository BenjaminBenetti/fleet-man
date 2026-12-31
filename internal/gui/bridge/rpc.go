package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// rpcParams names one FleetService call.
type rpcParams struct {
	Method  string           `json:"method"`
	Request json.RawMessage  `json:"request"`
	Target  *instanceVersion `json:"target"`
	// Local sends it to the local daemon whatever daemon the GUI is on.
	Local bool `json:"local"`
	// TimeoutMs bounds it; 0 is the default mutation deadline (unary) or none
	// (stream).
	TimeoutMs int `json:"timeoutMs"`
}

// A renderer can send a request before it learns that the bridge has
// switched daemons, or that the instance was replaced under the same name.
type instanceVersion struct {
	Gen         int    `json:"gen"`
	ContainerID string `json:"containerId"`
	// A saved shell can be restored in another connection generation.
	Endpoint *string `json:"endpoint,omitempty"`
}

func (l *link) checkInstance(v *instanceVersion, ref instanceRef) error {
	if v == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if v.Gen != l.gen || v.Endpoint != nil && *v.Endpoint != endpointKey() {
		return status.Error(codes.Aborted, "The Fleet daemon changed.")
	}
	for _, i := range fleetNamed(l.state, ref.Fleet).GetInstances() {
		if i.GetName() == ref.Instance && i.GetContainerId() == v.ContainerID {
			return nil
		}
	}
	return status.Error(codes.Aborted, "The instance changed.")
}

// fleetMethod is the descriptor of a FleetService method.
func fleetMethod(name string) (protoreflect.MethodDescriptor, error) {
	d, err := protoregistry.GlobalFiles.FindDescriptorByName("fleetgrpc.FleetService")
	if err != nil {
		return nil, err
	}
	m := d.(protoreflect.ServiceDescriptor).Methods().ByName(protoreflect.Name(name))
	if m == nil {
		return nil, fmt.Errorf("no such RPC %q", name)
	}
	return m, nil
}

func newMessage(d protoreflect.MessageDescriptor) (proto.Message, error) {
	t, err := protoregistry.GlobalTypes.FindMessageByName(d.FullName())
	if err != nil {
		return nil, err
	}
	return t.New().Interface(), nil
}

func (b *Bridge) prepareRPC(raw json.RawMessage, stream bool) (rpcParams, protoreflect.MethodDescriptor, proto.Message, error) {
	var p rpcParams
	if err := bind(raw, &p); err != nil {
		return p, nil, nil, err
	}
	md, err := fleetMethod(p.Method)
	if err != nil {
		return p, nil, nil, err
	}
	if md.IsStreamingClient() || md.IsStreamingServer() != stream {
		return p, nil, nil, fmt.Errorf("RPC %s cannot be called this way", p.Method)
	}
	req, err := newMessage(md.Input())
	if err != nil {
		return p, nil, nil, err
	}
	if len(p.Request) > 0 {
		if err := unmarshaler.Unmarshal(p.Request, req); err != nil {
			return p, nil, nil, fmt.Errorf("bad %s request: %w", p.Method, err)
		}
	}
	return p, md, req, nil
}

// invoker is the connection p goes to and what releases it.
func (b *Bridge) invoker(ctx context.Context, p rpcParams, req proto.Message) (grpc.ClientConnInterface, func(), error) {
	if p.Local {
		c, err := fleetclient.DialLocal(ctx)
		if err != nil {
			return nil, nil, err
		}
		return c.Invoker(), func() { _ = c.Close() }, nil
	}
	c, err := b.link.dial(ctx)
	if err != nil {
		return nil, nil, err
	}
	// Check after dialing. A later rebind closes this particular connection.
	if p.Target != nil {
		r, ok := req.(interface {
			GetFleet() string
			GetInstance() string
		})
		if !ok {
			return nil, nil, status.Error(codes.InvalidArgument, "Expected an instance request.")
		}
		if err := b.link.checkInstance(p.Target, instanceRef{r.GetFleet(), r.GetInstance()}); err != nil {
			return nil, nil, err
		}
	}
	return c.Invoker(), func() {}, nil
}

func fullMethod(md protoreflect.MethodDescriptor) string {
	return fmt.Sprintf("/%s/%s", md.Parent().FullName(), md.Name())
}

// rpcUnary relays a unary RPC.
func (b *Bridge) rpcUnary(c *Call, raw json.RawMessage) (any, error) {
	p, md, req, err := b.prepareRPC(raw, false)
	if err != nil {
		return nil, err
	}
	timeout := mutationTimeout
	if p.TimeoutMs > 0 {
		timeout = time.Duration(p.TimeoutMs) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(c.ctx, timeout)
	defer cancel()
	conn, release, err := b.invoker(ctx, p, req)
	if err != nil {
		return nil, err
	}
	defer release()
	reply, err := newMessage(md.Output())
	if err != nil {
		return nil, err
	}
	since := b.link.pushCount()
	if err := conn.Invoke(ctx, fullMethod(md), req, reply); err != nil {
		if status.Code(err) == codes.Unimplemented && !p.Local {
			if legacy, lerr := b.legacyReply(ctx, req); legacy != nil || lerr != nil {
				return legacy, lerr
			}
		}
		return nil, err
	}
	if st, ok := reply.(interface{ GetState() *fleetgrpc.State }); ok && !p.Local && st.GetState() != nil {
		b.link.noteState(st.GetState(), since)
	}
	return reply, nil
}

// rpcStream relays a server-streaming RPC, one event per message.
func (b *Bridge) rpcStream(c *Call, raw json.RawMessage) error {
	p, md, req, err := b.prepareRPC(raw, true)
	if err != nil {
		return err
	}
	ctx := c.ctx
	if p.TimeoutMs > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(p.TimeoutMs)*time.Millisecond)
		defer cancel()
	}
	conn, release, err := b.invoker(ctx, p, req)
	if err != nil {
		return err
	}
	defer release()
	stream, err := conn.NewStream(ctx, &grpc.StreamDesc{ServerStreams: true}, fullMethod(md))
	if err != nil {
		return err
	}
	if err := stream.SendMsg(req); err != nil && err != io.EOF {
		return err
	}
	if err := stream.CloseSend(); err != nil {
		return err
	}
	for {
		msg, err := newMessage(md.Output())
		if err != nil {
			return err
		}
		if err := stream.RecvMsg(msg); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		if err := c.Emit(msg); err != nil {
			return err
		}
	}
}
