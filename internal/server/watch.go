package server

import (
	"google.golang.org/grpc"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/flog"
)

// Watch is the server-streaming subscription that replaces the TUI's polling.
// It registers a subscriber and (optionally) emits an initial snapshot in a
// single hub turn, then pumps conflated StateChanged / RuntimeChanged events to
// the client until it disconnects or the server shuts down.
//
// The persisted snapshots come from the state poller (disk re-Load) and job
// writes, the runtime sidecar from the runtime pollers, the in-flight jobs
// (ActiveJobs) from the job manager, the Kubernetes connections
// (KubeClusters) from the kube manager, the automation agents' status
// (AutomationStatus) from the scheduler, and the latest notifications of the
// workflows' notify stages (WorkflowNotifications) from the runs. The per-job
// Job* events and
// reattach_job_ids are not used: a job's own stream carries its events.
func (s *service) Watch(req *fleetgrpc.WatchRequest, stream grpc.ServerStreamingServer[fleetgrpc.Event]) error {
	ctx := stream.Context()
	sub := newSubscriber(req.GetSubscribeRuntime())

	// Register + initial snapshot in ONE hub turn, so the snapshot reflects
	// every mutation up to that instant and is delivered before any live event.
	registered := make(chan struct{})
	ok := s.hub.post(func(h *hub) {
		h.addSub(sub)
		if req.GetIncludeInitialState() {
			if h.st != nil {
				sub.enqueueState(h.st)
			}
			if sub.wantRuntime && len(h.runtime) > 0 {
				items := make([]*fleetgrpc.InstanceRuntime, 0, len(h.runtime))
				for _, r := range h.runtime {
					items = append(items, cloneRuntime(r))
				}
				sub.enqueueRuntime(items)
			}
			// The current remote-MCP tunnel status, so the settings page shows
			// the right state the moment it attaches (not gated on runtime).
			if h.remoteMcp != nil {
				sub.enqueueRemoteMcp(h.remoteMcp)
			}
			// Likewise the attached microphone clients, for the selector.
			if h.micSources != nil {
				sub.enqueueMicSources(h.micSources)
			}
			if h.outputTargets != nil {
				sub.enqueueOutputTargets(h.outputTargets)
			}
			// The in-flight jobs, so provisioning rows show their step at once
			// (and a reconnecting client drops the steps of jobs that ended).
			if h.activeJobs != nil {
				sub.enqueueActiveJobs(h.activeJobs)
			}
			// The Kubernetes connections and their health, so Settings rows
			// and Deploy options draw from the first snapshot (empty when
			// there are none).
			if h.kubeClusters != nil {
				sub.enqueueKubeClusters(h.kubeClusters)
			}
			// The automation agents refused, queued or running, so the
			// automation view's agent rows say so from the start.
			if h.automationStatus != nil {
				sub.enqueueAutomationStatus(h.automationStatus)
			}
			// The latest workflow notifications: what a client has not told
			// its user of yet, it learns of here.
			if h.workflowNotes != nil {
				sub.enqueueWorkflowNotifications(h.workflowNotes)
			}
		}
		close(registered)
	})
	if !ok {
		return nil // hub already stopped (server shutting down)
	}
	select {
	case <-registered:
	case <-ctx.Done():
		return ctx.Err()
	}
	flog.Info("watch subscribed", "runtime", sub.wantRuntime)
	defer flog.Info("watch unsubscribed", "runtime", sub.wantRuntime)
	defer s.hub.post(func(h *hub) { h.removeSub(sub) })

	for {
		select {
		case <-ctx.Done():
			// Client disconnected.
			return nil
		case <-s.hub.done:
			// Server shutting down — end the stream cleanly so GracefulStop can
			// complete.
			return nil
		case <-sub.notify:
			st, rt, bo, fc, rm := sub.drain()
			if st != nil {
				ev := &fleetgrpc.Event{Kind: &fleetgrpc.Event_StateChanged{StateChanged: &fleetgrpc.StateChanged{State: st}}}
				if err := stream.Send(ev); err != nil {
					return err
				}
			}
			if len(rt) > 0 {
				ev := &fleetgrpc.Event{Kind: &fleetgrpc.Event_RuntimeChanged{RuntimeChanged: &fleetgrpc.RuntimeChanged{Runtime: rt}}}
				if err := stream.Send(ev); err != nil {
					return err
				}
			}
			for _, b := range bo {
				ev := &fleetgrpc.Event{Kind: &fleetgrpc.Event_BrowserOpen{BrowserOpen: b}}
				if err := stream.Send(ev); err != nil {
					return err
				}
			}
			for _, f := range fc {
				ev := &fleetgrpc.Event{Kind: &fleetgrpc.Event_FileCopy{FileCopy: f}}
				if err := stream.Send(ev); err != nil {
					return err
				}
			}
			if rm != nil {
				ev := &fleetgrpc.Event{Kind: &fleetgrpc.Event_RemoteMcpStatus{RemoteMcpStatus: rm}}
				if err := stream.Send(ev); err != nil {
					return err
				}
			}
			if ms := sub.takeMicSources(); ms != nil {
				ev := &fleetgrpc.Event{Kind: &fleetgrpc.Event_MicSources{MicSources: ms}}
				if err := stream.Send(ev); err != nil {
					return err
				}
			}
			if targets := sub.takeOutputTargets(); targets != nil {
				if err := stream.Send(&fleetgrpc.Event{Kind: &fleetgrpc.Event_OutputTargets{OutputTargets: targets}}); err != nil {
					return err
				}
			}
			if jobs := sub.takeActiveJobs(); jobs != nil {
				if err := stream.Send(&fleetgrpc.Event{Kind: &fleetgrpc.Event_ActiveJobs{ActiveJobs: jobs}}); err != nil {
					return err
				}
			}
			if clusters := sub.takeKubeClusters(); clusters != nil {
				if err := stream.Send(&fleetgrpc.Event{Kind: &fleetgrpc.Event_KubeClusters{KubeClusters: clusters}}); err != nil {
					return err
				}
			}
			if auto := sub.takeAutomationStatus(); auto != nil {
				if err := stream.Send(&fleetgrpc.Event{Kind: &fleetgrpc.Event_AutomationStatus{AutomationStatus: auto}}); err != nil {
					return err
				}
			}
			if notes := sub.takeWorkflowNotifications(); notes != nil {
				if err := stream.Send(&fleetgrpc.Event{Kind: &fleetgrpc.Event_WorkflowNotifications{WorkflowNotifications: notes}}); err != nil {
					return err
				}
			}
		}
	}
}
