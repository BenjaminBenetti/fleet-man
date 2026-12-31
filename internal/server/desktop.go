package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/backendutil"
	"github.com/BenjaminBenetti/fleet-man/internal/desktop"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetlaunch"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// The helper inside the instance owns desktop processes and names. The daemon
// only coordinates installs. Restarting it loses neither sessions nor the
// association between a stable session ID and its private display.
var desktopBackend = func(inst *fleet.Instance) backend.Backend {
	return backendutil.NewForInstance(inst, false)
}

func desktopInstance(fleetName, name string) (*fleet.Instance, error) {
	inst, err := resolveServerInstance(fleetName, name)
	if err != nil {
		return nil, err
	}
	if inst.Status != fleet.StatusRunning {
		return nil, status.Errorf(codes.FailedPrecondition, "desktop sessions need a running instance. %s/%s is %s", fleetName, name, inst.Status)
	}
	return inst, nil
}

// An install or a wait behind one can take minutes. A container rebuilt or
// recreated under the same name must never inherit a queued launch.
func checkDesktopInstance(fleetName string, previous *fleet.Instance) error {
	inst, err := desktopInstance(fleetName, previous.Name)
	if err != nil {
		return err
	}
	if inst.ContainerID != previous.ContainerID || inst.Backend != previous.Backend ||
		inst.WorkspaceDir != previous.WorkspaceDir || !inst.CreatedAt.Equal(previous.CreatedAt) {
		return status.Error(codes.Aborted, "the instance was replaced during desktop setup, please try again")
	}
	return nil
}

func (s *service) ListDesktopEnvironments(ctx context.Context, req *fleetgrpc.ListDesktopEnvironmentsRequest) (*fleetgrpc.ListDesktopEnvironmentsReply, error) {
	inst, err := desktopInstance(req.GetFleet(), req.GetInstance())
	if err != nil {
		return nil, err
	}
	p, err := probeDesktop(ctx, inst, desktopBackend(inst))
	if err != nil {
		return nil, err
	}
	reply := &fleetgrpc.ListDesktopEnvironmentsReply{Distro: p.Distribution}
	for _, e := range p.Environments {
		reply.Environments = append(reply.Environments, desktopOption(e, inst.Backend))
	}
	return reply, nil
}

// Suggest a rebuild only on backends where Fleet can request a GPU.
func desktopOption(e desktop.Environment, provider fleet.BackendType) *fleetgrpc.DesktopEnvironment {
	option := &fleetgrpc.DesktopEnvironment{
		Id: e.ID, Name: e.Name, Installed: e.Installed, UnavailableReason: e.UnavailableReason,
	}
	if e.MissingAccelerator {
		switch provider {
		case fleet.BackendCoder:
			option.UnavailableReason = "Choose a Coder template that provides a GPU render device (/dev/dri/renderD*)"
		case fleet.BackendCodespaces:
			option.UnavailableReason = "This desktop needs a Codespaces machine with a GPU render device (/dev/dri/renderD*)"
		case fleet.BackendKubernetes:
			option.CanRequestAccelerator = true
			option.UnavailableReason = "No GPU render device. In fleet settings, choose Auto under “Attach an accelerator” and rebuild on a GPU-enabled cluster."
		case fleet.BackendDevcontainer, "":
			option.CanRequestAccelerator = true
			option.UnavailableReason = "No GPU render device. Review “Attach an accelerator” in fleet settings. Changes apply after a rebuild."
		}
	}
	return option
}

// Only one package manager may run per instance. The in-instance lock also
// coordinates with tmux and the dotfiles when flock is available. A waiter
// must be cancellable even when the current installation takes a long time.
var desktopSetups sync.Map // backendCacheKey -> chan struct{} closed when setup finishes

func lockDesktopSetup(ctx context.Context, key string, step func(string)) (func(), error) {
	done := make(chan struct{})
	told := false
	for {
		if err := ctx.Err(); err != nil {
			return nil, status.FromContextError(err).Err()
		}
		previous, busy := desktopSetups.LoadOrStore(key, done)
		if !busy {
			return func() {
				desktopSetups.Delete(key)
				close(done)
			}, nil
		}
		if !told {
			step("Waiting for another desktop installation to finish")
			told = true
		}
		select {
		case <-ctx.Done():
			return nil, status.FromContextError(ctx.Err()).Err()
		case <-previous.(chan struct{}):
		}
	}
}

func desktopChoice(p desktop.Probe, id string) (desktop.Environment, error) {
	for _, e := range p.Environments {
		if e.ID == id {
			if e.UnavailableReason != "" {
				return e, status.Error(codes.FailedPrecondition, e.UnavailableReason)
			}
			return e, nil
		}
	}
	return desktop.Environment{}, status.Errorf(codes.InvalidArgument, "unknown desktop environment %q", id)
}

func (s *service) prepareDesktop(ctx context.Context, fleetName, environment string, inst *fleet.Instance, b backend.Backend, step func(string)) (string, error) {
	unlock, err := lockDesktopSetup(ctx, backendCacheKey(inst), step)
	if err != nil {
		return "", err
	}
	defer unlock()
	if err := checkDesktopInstance(fleetName, inst); err != nil {
		return "", err
	}
	step("Checking desktop packages")
	p, err := probeDesktop(ctx, inst, b)
	if err != nil {
		return "", err
	}
	e, err := desktopChoice(p, environment)
	if err != nil {
		return "", err
	}
	if !e.Installed {
		step("Installing " + e.Name)
		if err := ctx.Err(); err != nil {
			return "", status.FromContextError(err).Err()
		}
		if err := checkDesktopInstance(fleetName, inst); err != nil {
			return "", err
		}
		// Losing a client while the package manager is updating its database
		// must not cut that transaction in half or let a second one race it.
		if err := installDesktop(s.bgCtx, inst, b, environment, p, step); err != nil {
			return "", err
		}
		if err := ctx.Err(); err != nil {
			return "", status.FromContextError(err).Err()
		}
		if err := checkDesktopInstance(fleetName, inst); err != nil {
			return "", err
		}
		// Recheck as the ordinary workspace user, even on a backend with a
		// separate privileged exec class.
		step("Verifying " + e.Name)
		installed, err := probeDesktop(ctx, inst, b)
		if err != nil {
			return "", err
		}
		verified, err := desktopChoice(installed, environment)
		if err != nil {
			return "", err
		}
		if !verified.Installed {
			return "", status.Errorf(codes.FailedPrecondition, "%s is still missing required tools after installation", e.Name)
		}
	}
	step("Preparing the Fleet desktop helper")
	stillCurrent := func() error {
		if err := ctx.Err(); err != nil {
			return status.FromContextError(err).Err()
		}
		return checkDesktopInstance(fleetName, inst)
	}
	if err := stillCurrent(); err != nil {
		return "", err
	}
	// The transfer may itself span a rebuild. Recheck before the stager
	// replaces the binary, and again before the caller invokes it.
	if _, err := fleetlaunch.EnsureFresh(b, inst.WorkspaceDir, stillCurrent); err != nil {
		if _, ok := status.FromError(err); ok {
			return "", err
		}
		return "", status.Errorf(codes.Unavailable, "stage the Fleet desktop helper: %v", err)
	}
	return e.Name, stillCurrent()
}

func (s *service) CreateDesktop(req *fleetgrpc.CreateDesktopRequest, stream grpc.ServerStreamingServer[fleetgrpc.CreateDesktopEvent]) error {
	env, name := req.GetEnvironment(), strings.TrimSpace(req.GetName())
	if !desktop.ValidEnvironment(env) {
		return status.Error(codes.InvalidArgument, "unknown desktop environment")
	}
	if name != "" {
		if err := desktop.ValidateName(name); err != nil {
			return status.Error(codes.InvalidArgument, err.Error())
		}
	}
	inst, err := desktopInstance(req.GetFleet(), req.GetInstance())
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()
	step := func(text string) {
		if ctx.Err() == nil && stream.Send(&fleetgrpc.CreateDesktopEvent{Step: text}) != nil {
			cancel()
		}
	}
	b := desktopBackend(inst)
	label, err := s.prepareDesktop(ctx, req.GetFleet(), env, inst, b, step)
	if err != nil {
		return err
	}
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return status.Error(codes.Internal, "could not generate a desktop session ID")
	}
	id := hex.EncodeToString(token[:])
	// The helper detaches the supervisor. Once it starts, disconnecting a
	// stream can no longer reliably cancel the desktop on a remote backend.
	if err := stream.Send(&fleetgrpc.CreateDesktopEvent{Step: "Starting " + label, Launching: true}); err != nil {
		return err
	}
	raw, err := runDesktopHelper(ctx, inst, b, desktop.CreateArgs(id, env, name), 2*time.Minute)
	if err != nil {
		return err
	}
	var session desktop.Session
	if json.Unmarshal(raw, &session) != nil || session.ID != id || session.Environment != env ||
		desktop.ValidateName(session.Name) != nil || (name != "" && session.Name != name) {
		return status.Error(codes.DataLoss, "the desktop helper returned an invalid session")
	}
	if err := checkDesktopInstance(req.GetFleet(), inst); err != nil {
		return err
	}
	s.refreshDesktops(req.GetFleet(), inst)
	return stream.Send(&fleetgrpc.CreateDesktopEvent{Ready: desktopSessionProto(session)})
}

func (s *service) RenameDesktop(ctx context.Context, req *fleetgrpc.RenameDesktopRequest) (*fleetgrpc.RenameDesktopReply, error) {
	name := strings.TrimSpace(req.GetName())
	if err := desktop.ValidateName(name); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if err := s.changeDesktop(ctx, req.GetFleet(), req.GetInstance(), req.GetId(), desktop.RenameArgs(req.GetId(), name)); err != nil {
		return nil, err
	}
	return &fleetgrpc.RenameDesktopReply{}, nil
}

func (s *service) StopDesktop(ctx context.Context, req *fleetgrpc.StopDesktopRequest) (*fleetgrpc.StopDesktopReply, error) {
	if err := s.changeDesktop(ctx, req.GetFleet(), req.GetInstance(), req.GetId(), desktop.StopArgs(req.GetId())); err != nil {
		return nil, err
	}
	return &fleetgrpc.StopDesktopReply{}, nil
}

func (s *service) changeDesktop(ctx context.Context, fleetName, instance, id string, argv []string) error {
	if !desktop.ValidID(id) {
		return status.Error(codes.InvalidArgument, "invalid desktop session ID")
	}
	inst, err := desktopInstance(fleetName, instance)
	if err != nil {
		return err
	}
	if _, err = runDesktopHelper(ctx, inst, desktopBackend(inst), argv, 30*time.Second); err != nil {
		return err
	}
	s.refreshDesktops(fleetName, inst)
	return nil
}

func listDesktops(ctx context.Context, inst *fleet.Instance) ([]*fleetgrpc.DesktopSession, error) {
	raw, err := runDesktopHelper(ctx, inst, desktopBackend(inst), desktop.ListArgs(), 15*time.Second)
	if err != nil {
		return nil, err
	}
	return parseDesktopSessionsJSON(string(raw))
}

func parseDesktopSessionsJSON(raw string) ([]*fleetgrpc.DesktopSession, error) {
	var sessions []desktop.Session
	if err := json.Unmarshal([]byte(raw), &sessions); err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(sessions))
	var out []*fleetgrpc.DesktopSession
	for _, d := range sessions {
		if !desktop.ValidID(d.ID) || seen[d.ID] || !desktop.ValidEnvironment(d.Environment) || desktop.ValidateName(d.Name) != nil {
			return nil, errors.New("invalid desktop session list")
		}
		seen[d.ID] = true
		out = append(out, desktopSessionProto(d))
	}
	return out, nil
}

func desktopSessionProto(d desktop.Session) *fleetgrpc.DesktopSession {
	return &fleetgrpc.DesktopSession{
		Id: d.ID, Name: d.Name, Environment: d.Environment, EnvironmentName: desktop.EnvironmentName(d.Environment),
	}
}
