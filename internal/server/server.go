// Package server is the fleet daemon (fleetd): the single, long-running,
// per-user process that owns ~/.fleet and (in later phases) all backend
// operations. CLI and TUI clients talk to it over gRPC on a unix socket.
//
// This package is SERVER-ONLY. Client code (internal/cli, internal/tui,
// internal/fleetclient) must never import it — except internal/cli/server.go,
// which is the entrypoint that runs the daemon.
package server

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"syscall"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/create"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetpaths"
	"github.com/BenjaminBenetti/fleet-man/internal/flog"
	"github.com/BenjaminBenetti/fleet-man/internal/server/remote"
	"github.com/BenjaminBenetti/fleet-man/internal/server/sshtunnel"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
	"github.com/BenjaminBenetti/fleet-man/internal/version"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Serve runs the fleet server until ctx is cancelled (signal) or a Shutdown RPC
// arrives. It returns nil when another server already holds the lifetime lock
// (this invocation is a redundant spawn), so racing spawns exit cleanly.
func Serve(ctx context.Context) error {
	dir := fleetpaths.Dir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		flog.Error("fleet server start failed", "step", "mkdir", "err", err)
		return fmt.Errorf("create fleet dir: %w", err)
	}

	// Lifetime lock: exactly one fleet server per user. If another server holds
	// it, we're a redundant spawn (a client double-spawned, or a stale socket
	// fooled someone) — exit cleanly so the caller uses the existing server.
	lockFD, err := acquireServerLock()
	if err != nil {
		flog.Info("fleet server already running; redundant spawn exiting", "pid", os.Getpid())
		return nil
	}
	defer releaseLock(lockFD)

	// Armed once shutdown begins (below). Deferred here, right after the lock,
	// so it is disarmed LAST: it must cover every cleanup deferred after it.
	var hardExit *time.Timer
	defer func() {
		if hardExit != nil {
			hardExit.Stop()
		}
	}()

	// Holding the lifetime lock proves no other server exists, so any leftover
	// socket file is stale and safe to remove (net.Listen fails if it exists).
	sock := fleetpaths.SocketPath()
	if err := os.Remove(sock); err != nil && !os.IsNotExist(err) {
		flog.Error("fleet server start failed", "step", "remove-socket", "err", err)
		return fmt.Errorf("remove stale socket: %w", err)
	}

	lis, err := net.Listen("unix", sock)
	if err != nil {
		flog.Error("fleet server start failed", "step", "listen", "err", err)
		return fmt.Errorf("listen on %s: %w", sock, err)
	}
	// 0600: host-local, per-user. Unlike the bind-mounted control socket,
	// nothing cross-UID connects here.
	if err := os.Chmod(sock, 0o600); err != nil {
		_ = lis.Close()
		flog.Error("fleet server start failed", "step", "chmod", "err", err)
		return fmt.Errorf("chmod socket: %w", err)
	}

	// The Kubernetes pool a daemon served before in this process (tests)
	// ended with its shutdown: this one starts with a live one.
	renewKubePool()
	svc := newService()

	// Start the hub (the broadcast-model owner) and the state poller (the
	// non-authoritative source of truth that re-Loads state.json) on a context
	// cancelled at shutdown. Cancelling stops hub.run, which closes hub.done so
	// in-flight Watch pumps return — otherwise GracefulStop would block on a
	// long-lived Watch stream.
	hubCtx, cancelHub := context.WithCancel(ctx)
	defer cancelHub()
	// Background work spawned by RPC handlers (e.g. the TUI-connect buildkit
	// reconcile) derives from hubCtx so it stops on shutdown. Set before Serve
	// starts accepting RPCs, so no handler observes the zero value.
	svc.bgCtx = hubCtx
	// Records a previous daemon left mid-create/clone/rebuild have no job to
	// finish them any more: fail them before any RPC or the scheduler can start
	// a job of ours (interrupted_jobs.go), except the Kubernetes rebuilds the
	// reconciler undoes (kube_reconcile.go), which stay REBUILDING for it.
	svc.failInterruptedJobs()
	svc.applications.resume(hubCtx)
	// SSH-agent relay: every agent connection made on this host — the daemon's
	// own git clones (through SSH_AUTH_SOCK, redirected to it) and processes in
	// devcontainer instances (through a socket in each control directory) — is
	// relayed to the attached provider's agent, else to the agent this daemon
	// was started with. FLEET_SSH_AGENT_SOCK=off turns all of it off. Started
	// before anything that provisions (the scheduler), so the first instance
	// already finds its socket and the daemon's own clones the relay.
	agentRelayDone := startAgentRelay(hubCtx, svc.agent)
	// In-instance fleet MCP (issue #219): a socket in the control directory of
	// every instance of the fleets that have the Fleet MCP setting on. Like the
	// agent relay's, a new instance's socket is opened as soon as provisioning
	// creates its control directory, so its first shell already finds it.
	agentSocketReady := create.ControlDirReady
	create.ControlDirReady = func(fleetName, instanceName string) {
		if agentSocketReady != nil {
			agentSocketReady(fleetName, instanceName)
		}
		svc.instanceMCP.ensureInstance(fleetName, instanceName)
	}
	instanceMCPDone := make(chan struct{})
	go func() {
		defer close(instanceMCPDone)
		svc.instanceMCP.run(hubCtx)
	}()
	// On the way out, let the relay and the MCP sockets go before the process
	// exits (bounded): a socket file left behind is only replaced on the next
	// start, and one in an instance's control dir outlives a daemon started
	// with FLEET_SSH_AGENT_SOCK=off. The loops that write ~/.fleet (loops,
	// below) end within the same bound, so none writes after Serve returns.
	var loops []<-chan struct{}
	defer func() {
		cancelHub()
		deadline := time.After(3 * time.Second)
		for _, done := range append([]<-chan struct{}{agentRelayDone, instanceMCPDone}, loops...) {
			select {
			case <-done:
			case <-deadline:
				return
			}
		}
	}()

	go svc.hub.run(hubCtx)
	go runStatePoller(hubCtx, svc.hub)
	// The undo jobs of the interrupted Kubernetes rebuilds, and the
	// reconciler's background passes. Both wait for their cluster to be
	// judged usable, which happens only once fleetd serves.
	svc.kubeRecovery.start(hubCtx)
	// Runtime pollers (live status / stats+activity / sessions). Gated on a
	// runtime subscriber, so they stay idle until a TUI connects with
	// subscribe_runtime — no backend traffic for plain `fleet ls`.
	startRuntimePollers(hubCtx, svc.hub)
	loops = append(loops, goLoop(func() { pollProjectSettings(hubCtx) }))
	// The fleet status mod's files in each instance's control directory, while
	// the global setting is on (refreshed only while the runtime is polled).
	go newClaudeStatus(svc.hub).run(hubCtx)
	// Automation scheduler (issue #188): fires Schedule triggers and reaps idle
	// agents. Runs unconditionally — cron triggers must fire even when no TUI is
	// connected — and stops on shutdown via hubCtx.
	loops = append(loops, goLoop(func() { svc.runScheduler(hubCtx) }))

	// Control-socket listeners: the server owns every running instance's control
	// socket and turns received browser.open envelopes (from an in-container
	// `fleet launch` TUI) into BrowserOpen events the connected client execs
	// locally, and file.copy envelopes (from an in-container `fleet copy` / fc)
	// into FileCopy events the connected client performs the scp-style copy for.
	// Runs unconditionally (cheap: only running instances get a listener) and
	// tears down when hubCtx is cancelled.
	controlReg := newControlRegistry(func(fleetName, instanceName, url string) {
		svc.hub.post(func(h *hub) {
			h.broadcastBrowserOpen(&fleetgrpc.BrowserOpen{
				Url:      url,
				Fleet:    fleetName,
				Instance: instanceName,
			})
		})
	}, func(fleetName, instanceName, src, dst string, open bool) {
		svc.hub.post(func(h *hub) {
			h.broadcastFileCopy(&fleetgrpc.FileCopy{
				Fleet:    fleetName,
				Instance: instanceName,
				Src:      src,
				Dst:      dst,
				Open:     open,
			})
		})
	}, svc.hub.hasSubscribers)
	svc.control = controlReg
	go controlReg.run(hubCtx)
	// The Kubernetes pods' in-pod sockets: which each pod binds, and the
	// connections their agents relay, served by the same handlers as the host
	// sockets' (control registry, agent relay, instance MCP).
	go svc.podAgents.run(hubCtx)

	// Virtual microphone: keeps a sink inside every running instance while a
	// microphone provider (a TUI's Mic stream) is attached and the feature is on.
	// Idle — no config reads, no execs — whenever no provider is attached.
	go svc.mic.run(hubCtx)
	go svc.output.run(hubCtx)
	loops = append(loops, goLoop(func() {
		<-hubCtx.Done()
		svc.applications.close()
	}))

	grpcServer := grpc.NewServer(grpc.ChainStreamInterceptor(endStreamsOnShutdown(hubCtx)))
	fleetgrpc.RegisterFleetServiceServer(grpcServer, svc)

	// MCP HTTP server: a second listener exposing the non-interactive CLI subset
	// as MCP tools (see mcp.go). Auxiliary to gRPC — startMCPServer returns
	// (nil, 0) if it can't bind, in which case the daemon runs without MCP. The
	// deferred Shutdown drains it and removes the port file on every return path,
	// mirroring the version-file handling below.
	mcpHTTP, mcpPort := startMCPServer(svc)
	if mcpHTTP != nil {
		defer func() {
			// Bounded drain: an MCP tool wedged on a stuck backend (e.g. a hung
			// docker exec) must not pin daemon teardown. Give in-flight requests a
			// few seconds, then force-close so Serve always returns. Tool handlers
			// also watch hubCtx (cancelled above), so they normally unblock first.
			sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := mcpHTTP.Shutdown(sctx); err != nil {
				_ = mcpHTTP.Close()
			}
			// Remove only the liveness hint. The token and env snippet persist
			// across restarts so configured MCP clients (mcp.json) keep working.
			_ = os.Remove(fleetpaths.McpPortPath())
		}()
	}

	// State backup loop: snapshots ~/.fleet's durable state (config/state/mcp
	// files) to ~/.fleet/backup/<date>/<hour>.tar.xz every hour and prunes
	// archives older than the retention window. Unconditional and stops on
	// shutdown via hubCtx. Launched AFTER startMCPServer so its immediate
	// first-tick snapshot already sees the freshly-written mcp.port/token/env
	// files instead of racing them.
	loops = append(loops, goLoop(func() { svc.runBackupLoop(hubCtx) }))

	// Log rotation loop: at 3am local it cuts the shared event log
	// (~/.fleet/fleet.log) into ~/.fleet/logs/fleetd/<date>.log and prunes dated
	// logs past the retention window, so the append-only trail every fleet process
	// writes to can't grow without bound. Unconditional and stops on shutdown via
	// hubCtx, like the backup loop above.
	loops = append(loops, goLoop(func() { svc.runLogRotateLoop(hubCtx) }))

	// Tunnel-facing servers fed by the gateway tunnel demux (no extra port/socket):
	//   - gRPC: the SAME FleetService as the local unix socket, but gated by the
	//     MCP bearer token (the local socket stays auth-less). Tunneled whenever
	//     both ends negotiate FeatureGRPC.
	//   - webhook: the automation webhook receiver, UNauthenticated (the unguessable
	//     public URL is the capability, like the MCP proxy). Tunneled whenever both
	//     ends negotiate FeatureWebhook.
	//   - registry: the pull-only gateway image server (each request carries a
	//     connection's own pull credential). Tunneled whenever both ends
	//     negotiate FeatureRegistry.
	// Both ride the same tunnel and are only wired when MCP is up (we need its
	// loopback port for the tunnel to come up at all). The webhook receiver, unlike
	// gRPC, does NOT need the MCP token, so it is wired independently of it.
	//
	// newTokenGatedServer builds a grpc.Server serving the SAME FleetService,
	// gated by the MCP bearer token — the shape both remote transports serve:
	// the gateway tunnel (below) and the SSH loopback listener (sshlisten.go).
	newTokenGatedServer := func() (*grpc.Server, error) {
		token, err := loadOrCreateMCPToken()
		if err != nil {
			return nil, fmt.Errorf("load bearer token: %w", err)
		}
		authUnary, authStream := bearerAuthInterceptors(token)
		gs := grpc.NewServer(grpc.ChainUnaryInterceptor(authUnary), grpc.ChainStreamInterceptor(authStream, endStreamsOnShutdown(hubCtx)))
		fleetgrpc.RegisterFleetServiceServer(gs, svc)
		return gs, nil
	}

	var remoteOpts []remote.Option
	if mcpPort != 0 {
		webhookLis := remote.NewChanListener()
		webhookSrv := &http.Server{Handler: svc.webhookHandler()}
		go func() { _ = webhookSrv.Serve(webhookLis) }()
		defer webhookSrv.Close()
		remoteOpts = append(remoteOpts, remote.WithWebhookListener(webhookLis))

		if tunnelGRPC, err := newTokenGatedServer(); err == nil {
			grpcLis := remote.NewChanListener()
			go func() { _ = tunnelGRPC.Serve(grpcLis) }()
			defer tunnelGRPC.Stop()
			remoteOpts = append(remoteOpts, remote.WithGRPCListener(grpcLis))
		} else {
			flog.Warn("remote grpc: load token", "err", err)
		}
	}
	// Image delivery to the Kubernetes connections, and the gateway image
	// server ("Enable Image Registry", the tunnel's registry listener)
	// while the tunnel can come up at all. Serves until hubCtx ends.
	remoteOpts = append(remoteOpts, svc.kube.startImages(hubCtx, mcpPort != 0)...)

	// Remote fleet via SSH (no gateway): the token-gated server on a loopback
	// port, converged from config like the tunnel. Independent of MCP being up
	// — it needs only the token. Stopped (and ssh.port removed) on shutdown.
	svc.sshListen = &sshListener{
		newServer: newTokenGatedServer,
		publish: func(addr, errMsg string) {
			svc.hub.post(func(h *hub) { h.setSSHStatus(addr, errMsg) })
		},
	}
	defer svc.sshListen.Stop()

	// Outbound ssh forwards to this user's ssh:// armada remotes (client-side
	// role of the same feature). Torn down with the daemon.
	svc.sshTunnels = sshtunnel.New(hubCtx)
	defer svc.sshTunnels.Close()

	// Remote gateway tunnel: an outbound, OPT-IN connection that exposes the
	// loopback MCP server ("Enable Remote MCP") and/or the gRPC server above
	// ("Enable Remote Fleet") to the internet through a remote fleet gateway.
	// Like MCP itself it is auxiliary — the supervisor stays idle until the
	// config enables a traffic kind, and a connect failure only affects remote
	// access, never the local daemon. It publishes its status (incl. the
	// gateway-assigned Public MCP URL / Public GRPC URL) through the hub so the
	// TUI settings page reflects it live.
	svc.remote = remote.NewManager(mcpPort, versionOrDev(), func(st *fleetgrpc.RemoteMcpStatus) {
		svc.hub.post(func(h *hub) { h.broadcastRemoteMcpStatus(st) })
	}, remoteOpts...)
	svc.kube.attachTunnel(svc.remote)
	go svc.remote.Run(hubCtx)
	if cfg, err := state.LoadConfig(); err == nil {
		svc.reconcileRemote(cfg.RemoteMcpSettings)
	} else {
		flog.Warn("remote mcp: load config", "err", err)
	}

	writeVersionFile()
	defer func() { _ = os.Remove(fleetpaths.VersionFilePath()) }()

	flog.Info("fleet server started", "pid", os.Getpid(), "socket", sock, "version", versionOrDev(), "mcpPort", mcpPort)

	serveErr := make(chan error, 1)
	go func() { serveErr <- grpcServer.Serve(lis) }()
	// Kubernetes connections: every cluster call (probes, Lease renewals,
	// credential plugins) starts here, after fleetd serves, so a cluster that
	// is unreachable or a login plugin that hangs never delays a Hello. Stops
	// with hubCtx.
	go svc.kube.run(hubCtx)
	// The Kubernetes instances' pods: informers, restarts, crash-loop parking
	// and agent supervision, with or without a TUI. Like the connections,
	// nothing reaches a cluster before fleetd serves.
	go svc.kubePods.run(hubCtx)
	// The fleets' shared folders on their clusters, kept converged with the
	// daemon host's; the shutdown flushes them after hubCtx is gone, so the
	// sync runs on a context of its own.
	shareKick = svc.shareSync.kickCluster
	go svc.shareSync.run(hubCtx)
	// The fleets' shares moving to their connection's shared StorageClass
	// once it changed.
	go svc.shareMoves.run(hubCtx)

	select {
	case <-ctx.Done():
		flog.Info("fleet server stopping (signal)", "pid", os.Getpid())
	case <-svc.shutdownCh:
		flog.Info("fleet server stopping (Shutdown RPC)", "pid", os.Getpid())
	case err := <-serveErr:
		if err != nil {
			flog.Error("fleet server crashed", "err", err)
			return fmt.Errorf("serve: %w", err)
		}
		return nil
	}

	// From here the daemon MUST exit. Stopping closes the listener (which
	// unlinks the socket) while the lifetime lock is still held, so a daemon
	// that lingers is one no client can reach and no replacement can start
	// next to. Whatever is left running when the limit passes is abandoned.
	hardExit = time.AfterFunc(shutdownHardLimit, func() {
		flog.Error("fleet server shutdown wedged; exiting", "pid", os.Getpid(), "after", shutdownHardLimit)
		exitProcess(1)
	})
	// The bounded shutdown (shutdown.go): the shim's RPCs are refused first,
	// then every stream, loop and job is cancelled (hubCtx), and the ordered
	// steps run in their budget alongside the gRPC drain.
	svc.beginShutdown()
	cancelHub()
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		stopGRPC(grpcServer, drainTimeout)
	}()
	runShutdownSteps(shutdownBudget, svc.shutdownSteps())
	<-drained
	return nil
}

// goLoop runs loop on a goroutine of its own and returns a channel closed
// once it returns.
func goLoop(loop func()) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		loop()
	}()
	return done
}

var (
	// drainTimeout is how long shutdown lets in-flight RPCs finish before
	// their connections are closed under them.
	drainTimeout = 3 * time.Second
	// shutdownHardLimit bounds the whole shutdown, deferred cleanup included.
	shutdownHardLimit = 20 * time.Second
	// exitProcess is os.Exit; a var so a test can observe the hard exit
	// instead of dying of it.
	exitProcess = os.Exit
)

// stopGRPC drains gs, giving in-flight RPCs up to grace to finish. GracefulStop
// alone waits for EVERY handler to return, and a handler has no reason to: a
// long-lived stream runs for as long as its client stays connected, and one
// parked in a backend call does not watch its context.
func stopGRPC(gs *grpc.Server, grace time.Duration) {
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		gs.GracefulStop()
	}()
	select {
	case <-drained:
	case <-time.After(grace):
		flog.Warn("fleet server: RPCs still in flight after the drain window; closing their connections", "after", grace)
		// Not waited for: GracefulStop keeps waiting on the handlers (holding
		// the server's mutex once the connections are gone), and Stop can
		// queue behind it. The connections close either way — here, or when
		// the process exits.
		go gs.Stop()
	}
}

// endStreamsOnShutdown cancels every stream's context once done is (the serve
// loop's hubCtx), so a stream held open by a connected client — a TUI's Mic or
// SSHAgent, a job relay, a log tail — ends at shutdown rather than holding the
// drain. The client is told Unavailable, which is what it would see had the
// connection dropped, and reconnects to the daemon's replacement.
func endStreamsOnShutdown(done context.Context) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		ctx, cancel := context.WithCancel(ss.Context())
		defer cancel()
		defer context.AfterFunc(done, cancel)()
		err := handler(srv, &shutdownStream{ServerStream: ss, ctx: ctx})
		if err != nil && done.Err() != nil {
			return status.Error(codes.Unavailable, "fleet server is shutting down")
		}
		return err
	}
}

// shutdownStream is a ServerStream whose context also ends at daemon shutdown.
type shutdownStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *shutdownStream) Context() context.Context { return s.ctx }

// acquireServerLock takes the exclusive flock held for the server's whole
// lifetime. The returned *os.File must stay open to hold the lock.
//
// It retries briefly rather than failing on first contention: during a restart
// the outgoing server releases this lock a moment after it stops serving, and
// the incoming server (spawned once the old one stopped answering) should win it
// rather than exit as "redundant". A genuinely-redundant spawn (another healthy
// server holding the lock the whole window) simply waits it out, then exits.
func acquireServerLock() (*os.File, error) {
	f, err := os.OpenFile(fleetpaths.ServerLockPath(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		lockErr := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if lockErr == nil {
			return f, nil
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, lockErr
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func releaseLock(f *os.File) {
	if f == nil {
		return
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_ = f.Close()
}

// writeVersionFile records the running version as a cheap pre-dial hint. It is
// never authoritative — clients verify via the Hello handshake.
func writeVersionFile() {
	_ = os.WriteFile(fleetpaths.VersionFilePath(), []byte(versionOrDev()), 0o600)
}

func versionOrDev() string {
	if version.Version == "" {
		return "dev"
	}
	return version.Version
}
