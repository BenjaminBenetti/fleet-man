package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/admiralmcp"
	"github.com/BenjaminBenetti/fleet-man/internal/admiralskill"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
	"github.com/BenjaminBenetti/fleet-man/internal/gui/plugins"
	"github.com/BenjaminBenetti/fleet-man/internal/portforward"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// services is what the GUI does on the user's machine on the daemon's behalf.
type services struct {
	b   *Bridge
	ctx context.Context
	end context.CancelFunc

	forwards *portforward.Manager
	browsers *browsers
	// codeServers are the proxies of the editor panels' VS Code.
	codeServers *codeServers
	copies      *copies
	hostKeys    *hostKeys
	audio       *audio
	agent       *agentProvider
	armada      *armada
	prefs       *prefs
	plugins     *plugins.Manager
	stored      plugins.Store
	// registries offer plugins to install, and updates of those installed.
	registries *plugins.Registries

	// configMu serializes whole-Config read-modify-writes from this GUI.
	configMu sync.Mutex
	// config is the current daemon's, nil until it arrived.
	cfgMu     sync.Mutex
	config    *fleetgrpc.Config
	outputRev uint64
	// cfgMu serializes admission of reconnect reloads with cancellation.
	reloads sync.WaitGroup
}

func newServices(b *Bridge) *services {
	ctx, cancel := context.WithCancel(b.ctx)
	s := &services{b: b, ctx: ctx, end: cancel, forwards: portforward.NewManager()}
	s.browsers = newBrowsers(b, s)
	s.codeServers = newCodeServers(s)
	s.copies = newCopies(b)
	s.hostKeys = newHostKeys(b)
	s.audio = newAudio(b, ctx)
	s.agent = newAgentProvider(b, ctx)
	s.armada = newArmada(b)
	s.prefs = newPrefs(b)
	s.plugins = &plugins.Manager{Logf: b.logf, Changed: func(p plugins.Snapshot) {
		b.Retain("plugins", p)
		// A plugin changed on disk may no longer be as it was installed.
		if reg := s.registries; reg != nil {
			go reg.Publish()
		}
	}}
	s.registries = &plugins.Registries{Manager: s.plugins, Logf: b.logf, Changed: func(r plugins.RegistrySnapshot) { b.Retain("registries", r) }}
	return s
}

func (s *services) start() {
	_ = admiralskill.EnsureInstalled()
	go admiralmcp.EnsureInstalledEventually(30 * time.Second)
	go s.armada.run(s.ctx)
	go s.releases(s.ctx)
	go s.startPlugins()
	go s.registries.Run(s.ctx)
}

func (s *services) stop() {
	s.cfgMu.Lock()
	s.end()
	s.cfgMu.Unlock()
	s.reloads.Wait()
	s.forwards.Shutdown()
	s.codeServers.drop()
	s.audio.wait(2 * time.Second)
}

// connected runs on every (re)connect of the Watch stream.
func (s *services) connected(gen int) {
	s.cfgMu.Lock()
	if s.ctx.Err() != nil {
		s.cfgMu.Unlock()
		return
	}
	s.reloads.Add(1)
	s.outputRev = 0
	s.cfgMu.Unlock()
	go func() {
		defer s.reloads.Done()
		for backoff := time.Second; gen == s.b.link.generation() && s.ctx.Err() == nil; backoff = min(2*backoff, 30*time.Second) {
			ctx, cancel := context.WithTimeout(s.ctx, mutationTimeout)
			_, err := s.reloadConfig(ctx)
			cancel()
			if err == nil {
				return
			}
			s.b.logf("gui: load config: %v", err)
			select {
			case <-s.ctx.Done():
			case <-time.After(backoff):
			}
		}
	}()
}

// switched drops what belongs to the daemon being left.
func (s *services) switched() {
	s.forwards.Shutdown()
	s.pushForwards()
	s.browsers.reset()
	s.codeServers.drop()
	s.cfgMu.Lock()
	s.config, s.outputRev = nil, 0
	s.cfgMu.Unlock()
	s.b.Forget("config")
	s.copies.drop()
	s.audio.sync(nil)
	s.agent.sync()
}

// ---- config ----------------------------------------------------------------

// reloadConfig fetches and adopts the daemon's Config.
func (s *services) reloadConfig(ctx context.Context) (*fleetgrpc.Config, error) {
	gen := s.b.link.generation()
	var cfg *fleetgrpc.Config
	err := s.b.link.call(ctx, mutationTimeout, func(ctx context.Context, svc fleetgrpc.FleetServiceClient) error {
		reply, err := svc.GetConfig(ctx, &fleetgrpc.GetConfigRequest{})
		cfg = reply.GetConfig()
		return err
	})
	if err != nil {
		return nil, err
	}
	if gen == s.b.link.generation() {
		s.adoptConfig(cfg)
	}
	return cfg, nil
}

// adoptConfig makes cfg the GUI's copy of the daemon's Config.
func (s *services) adoptConfig(cfg *fleetgrpc.Config) {
	if cfg == nil {
		return
	}
	s.cfgMu.Lock()
	s.config = proto.CloneOf(cfg)
	s.cfgMu.Unlock()
	s.b.Retain("config", cfg)
	s.audio.sync(cfg)
}

// currentConfig is the adopted Config, or a fetched one.
func (s *services) currentConfig(ctx context.Context) (*fleetgrpc.Config, error) {
	s.cfgMu.Lock()
	cfg := s.config
	s.cfgMu.Unlock()
	if cfg != nil {
		return cfg, nil
	}
	return s.reloadConfig(ctx)
}

// patchConfig applies a merge patch to the daemon's whole Config.
func (s *services) patchConfig(ctx context.Context, patch json.RawMessage) (*fleetgrpc.Config, error) {
	s.configMu.Lock()
	defer s.configMu.Unlock()
	var out *fleetgrpc.Config
	err := s.b.link.call(ctx, 2*mutationTimeout, func(ctx context.Context, svc fleetgrpc.FleetServiceClient) error {
		got, err := svc.GetConfig(ctx, &fleetgrpc.GetConfigRequest{})
		if err != nil {
			return err
		}
		cfg := got.GetConfig()
		if cfg == nil {
			cfg = &fleetgrpc.Config{}
		}
		before := proto.CloneOf(cfg)
		if err := mergePatch(cfg.ProtoReflect(), patch); err != nil {
			return err
		}
		reply, err := svc.SetConfig(ctx, &fleetgrpc.SetConfigRequest{Config: cfg})
		if err != nil {
			if remoteSaveBounced(before, cfg, err) {
				out = cfg
				s.b.Notify("success", "Settings saved — remote connection restarting to apply them")
				return nil
			}
			return err
		}
		out = reply.GetConfig()
		s.cfgMu.Lock()
		s.outputRev = max(s.outputRev, reply.GetOutputRevision())
		s.cfgMu.Unlock()
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.adoptConfig(out)
	return out, nil
}

// remoteSaveBounced reports whether a save's error is what applying it looks
// like from a remote client: a changed remote setting restarts the tunnel that
// the reply would have come over. An error while dialing never delivered it.
func remoteSaveBounced(before, after *fleetgrpc.Config, err error) bool {
	st := status.Convert(err)
	return st.Code() == codes.Unavailable && fleetclient.IsRemote() &&
		!strings.Contains(st.Message(), "Error while dialing") &&
		!proto.Equal(before.GetRemoteMcp(), after.GetRemoteMcp())
}

// micSettings adopts the microphone settings a Watch push carries: another
// client may have changed them.
func (s *services) micSettings(m *fleetgrpc.MicSettings) {
	if m == nil {
		return
	}
	s.mutateConfig(func(c *fleetgrpc.Config) { c.Mic = proto.CloneOf(m) })
}

func (s *services) outputSettings(o *fleetgrpc.OutputTargets) bool {
	s.cfgMu.Lock()
	if o.GetRevision() < s.outputRev {
		s.cfgMu.Unlock()
		return false
	}
	s.outputRev = o.GetRevision()
	s.cfgMu.Unlock()
	if o.GetSettings() != nil {
		s.mutateConfig(func(c *fleetgrpc.Config) { c.Output = proto.CloneOf(o.GetSettings()) })
	}
	return true
}

func (s *services) mutateConfig(fn func(*fleetgrpc.Config)) {
	s.cfgMu.Lock()
	if s.config == nil {
		s.cfgMu.Unlock()
		return
	}
	cfg := proto.CloneOf(s.config)
	fn(cfg)
	same := proto.Equal(cfg, s.config)
	s.cfgMu.Unlock()
	if same {
		s.audio.sync(cfg) // a provider that ended on its own may start again
		return
	}
	s.adoptConfig(cfg)
}

// ---- fleet settings ----------------------------------------------------------

const settingsAttempts = 3

// editSettings is a read-modify-write of a fleet's settings that never loses
// another client's concurrent change: the write names the settings it started
// from, and a refused one is tried again on the settings that won.
func (s *services) editSettings(ctx context.Context, fleetName string, edit func(*fleetgrpc.FleetSettings) error) (*fleetgrpc.MutationReply, error) {
	var out *fleetgrpc.MutationReply
	since := s.b.link.pushCount()
	for attempt := 1; ; attempt++ {
		err := s.b.link.call(ctx, 2*mutationTimeout, func(ctx context.Context, svc fleetgrpc.FleetServiceClient) error {
			st, err := svc.GetState(ctx, &fleetgrpc.GetStateRequest{})
			if err != nil {
				return err
			}
			f := fleetNamed(st.GetState(), fleetName)
			if f == nil {
				return fmt.Errorf("fleet %s not found", fleetName)
			}
			base := f.GetSettings()
			if base == nil {
				base = &fleetgrpc.FleetSettings{}
			}
			next := proto.CloneOf(base)
			if err := edit(next); err != nil {
				return err
			}
			if proto.Equal(base, next) {
				out = &fleetgrpc.MutationReply{State: st.GetState()}
				return nil
			}
			out, err = svc.SetFleetSettings(ctx, &fleetgrpc.SetFleetSettingsRequest{
				Fleet: fleetName, Settings: next, ExpectedSettings: base,
			})
			return err
		})
		if err == nil {
			s.b.link.noteState(out.GetState(), since)
			return out, nil
		}
		if !aborted(err) || attempt == settingsAttempts {
			return nil, err
		}
	}
}

func fleetNamed(st *fleetgrpc.State, name string) *fleetgrpc.Fleet {
	return st.GetFleets()[name]
}
