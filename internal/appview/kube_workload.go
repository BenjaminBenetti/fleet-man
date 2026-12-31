package appview

import (
	"cmp"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"google.golang.org/protobuf/proto"
)

// Decode only the fields the map uses. Commands and args are local
// recognition inputs. Container environment and annotations aren't read.
type kubeContainer struct {
	Name, Image   string
	Command, Args []string
	Ports         []struct {
		ContainerPort uint32
		Protocol      string
	}
	Resources kubeResourcesSpec
}

type kubeResourcesSpec struct {
	Limits struct{ Memory string }
}

type kubePodSpec struct {
	NodeName       string
	RestartPolicy  string
	Containers     []kubeContainer
	InitContainers []kubeContainer
	Resources      kubeResourcesSpec
}

type kubeTemplate struct {
	Metadata struct{ Labels kubeLabels }
	Spec     kubePodSpec
}

type kubeLabels struct {
	App string `json:"app.kubernetes.io/name"`
}

type kubeState struct {
	Running    *struct{}
	Waiting    *struct{ Reason, Message string }
	Terminated *struct {
		ExitCode        int32
		Reason, Message string
		FinishedAt      time.Time
	}
}

type kubeContainerStatus struct {
	Name             string
	Ready            bool
	RestartCount     uint32
	State, LastState kubeState
}

type kubeObject struct {
	Kind     string
	Metadata struct {
		Namespace, Name, UID                 string
		Generation                           int64
		ResourceVersion                      string
		Labels                               kubeLabels
		CreationTimestamp, DeletionTimestamp time.Time
		OwnerReferences                      []struct {
			Controller bool
			Kind, UID  string
		}
	}
	Spec struct {
		kubePodSpec
		Replicas       *uint32
		Paused         bool
		UpdateStrategy struct{ Type string }
		Suspend        bool
		Template       kubeTemplate
		JobTemplate    struct {
			Spec struct{ Template kubeTemplate }
		}
	}
	Status struct {
		Phase, Reason, Message                   string
		ContainerStatuses, InitContainerStatuses []kubeContainerStatus
		DesiredNumberScheduled                   uint32
		LastSuccessfulTime                       time.Time
		Conditions                               []struct {
			Type, Status, Reason, Message string
			LastTransitionTime            time.Time
		}
	}
}

var kubeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]{0,252}$`)

func (o *kubeObject) visible() bool {
	switch o.Metadata.Namespace {
	case "kube-system", "kube-public", "kube-node-lease", "local-path-storage", "kubernetes-dashboard":
		return false
	}
	return o.Metadata.DeletionTimestamp.IsZero() && kubeName.MatchString(o.Metadata.Namespace) &&
		kubeName.MatchString(o.Metadata.Name) && kubeName.MatchString(o.Metadata.UID)
}

// Kubernetes timestamps have second precision. Break ties for replicas
// started together so the selected log stream stays on the same pod.
func kubeNewest(a, b *kubeObject) int {
	return cmp.Or(b.Metadata.CreationTimestamp.Compare(a.Metadata.CreationTimestamp), cmp.Compare(a.Metadata.UID, b.Metadata.UID))
}

func (o *kubeObject) owner() string {
	for _, ref := range o.Metadata.OwnerReferences {
		if ref.Controller && kubeResources[ref.Kind] != "" {
			return ref.UID
		}
	}
	return ""
}

// Follow controller UIDs, not pod name prefixes. Missing owners (e.g. a
// Deployment deleted before its ReplicaSets) disappear with the workload.
func (o *kubeObject) root(objects map[string]*kubeObject) *kubeObject {
	for range 4 {
		id := o.owner()
		if id == "" {
			return o
		}
		next := objects[id]
		if next == nil || next.Metadata.Namespace != o.Metadata.Namespace {
			return nil
		}
		o = next
	}
	return nil
}

type kubeWorkload struct {
	*kubeObject
	pods []*kubeObject
	job  *kubeObject // newest run of a CronJob
}

func (c kubeClient) mapWorkloads(e kubeEndpoint, uid string, objects map[string]*kubeObject, stats map[string]kubeUsage) part {
	roots := make(map[string]*kubeWorkload)
	for _, o := range objects {
		top := o.root(objects)
		if top == nil {
			continue
		}
		w := roots[top.Metadata.UID]
		if w == nil {
			w = &kubeWorkload{kubeObject: top}
			roots[top.Metadata.UID] = w
		}
		switch o.Kind {
		case "Pod":
			w.pods = append(w.pods, o)
		case "Job":
			if w.job == nil || kubeNewest(o, w.job) < 0 {
				w.job = o
			}
		}
	}

	p := part{Targets: make(map[string]target)}
	groups := make(map[string]bool)
	local := e.hasNode && !e.remote && e.server != "" && uid != ""
	if uid == "" {
		uid = url.PathEscape(e.context)
	}
	for _, id := range slices.Sorted(maps.Keys(roots)) {
		w := roots[id]
		ns := w.Metadata.Namespace
		group := "kube/" + uid + "/" + ns
		if !groups[group] {
			groups[group] = true
			p.Groups = append(p.Groups, &fleetgrpc.AppGroup{Id: group, Name: ns, Kind: "kubernetes", Where: e.name})
		}
		n := &fleetgrpc.AppNode{Id: group + "/" + w.Kind + "/" + w.Metadata.Name, Group: group, Name: w.Metadata.Name}
		p.Nodes = append(p.Nodes, n)
		pod, container := w.fill(n, stats)
		if local {
			t := c.target(e, uid, w.kubeObject)
			if t.offer(n, w.kubeObject) {
				p.Targets[n.Id] = target{workload: &t}
			}
		}
		if pod == nil || !kubeName.MatchString(container.Name) {
			continue
		}
		if (!e.remote || e.remoteLogs) && (container.State.Running != nil || container.State.Terminated != nil || container.LastState.Terminated != nil) {
			n.Actions = append(n.Actions, "logs")
			t := c.logTarget(pod, container)
			t.workload = p.Targets[n.Id].workload
			p.Targets[n.Id] = t
		}
		if container.State.Running != nil && (!e.remote || e.remoteShell) {
			n.Actions = append(n.Actions, "shell")
			n.Shell = &fleetgrpc.AppShell{Context: e.context, Namespace: ns, Pod: pod.Metadata.Name, Container: container.Name}
			if local {
				n.Forwardable = pod.tcpPorts()
				if len(n.Forwardable) > 0 {
					// Every container in a pod shares the network namespace.
					n.Ports = append(n.Ports, n.Forwardable...)
					slices.Sort(n.Ports)
					n.Ports = slices.Compact(n.Ports)
					n.Actions = append(n.Actions, "forward")
					t := p.Targets[n.Id]
					dest := c.target(e, uid, pod)
					t.Forward = dest.forward
					n.ActionToken = actionToken(n.ActionToken, dest.token(), t.Key)
					p.Targets[n.Id] = t
				}
			}
		}
	}
	return p
}

func (w *kubeWorkload) identify(n *fleetgrpc.AppNode) string {
	template := w.Spec.Template
	switch w.Kind {
	case "Pod":
		template.Spec = w.Spec.kubePodSpec
	case "CronJob":
		template = w.Spec.JobTemplate.Spec.Template
	}
	n.Kind = "service"
	if len(template.Spec.Containers) == 0 {
		return ""
	}
	container := template.Spec.Containers[0]
	n.Image = display(container.Image)
	f := Facts{Image: container.Image, Kube: true, Argv: slices.Concat(container.Command, container.Args),
		AppLabel: cmp.Or(template.Metadata.Labels.App, w.Metadata.Labels.App)}
	for _, p := range container.Ports {
		if port := p.ContainerPort; port > 0 && port <= 65535 {
			n.Ports = append(n.Ports, port)
			f.Ports = append(f.Ports, int(port))
		}
	}
	r := identify(f)
	n.Kind, n.Product, n.Runtime = r.Kind, r.Product, r.Runtime
	return container.Name
}

// Make one node for a controller, even with no pods. Prefer the container
// in trouble as the log target, otherwise a stable representative replica.
func (w *kubeWorkload) fill(n *fleetgrpc.AppNode, stats map[string]kubeUsage) (*kubeObject, kubeContainerStatus) {
	main := w.identify(n)
	isJob := w.Kind == "Job" || w.Kind == "CronJob"
	if isJob {
		n.Kind = "job"
	} else {
		replicas := &fleetgrpc.AppReplicas{Want: 1}
		if w.Spec.Replicas != nil {
			replicas.Want = *w.Spec.Replicas
		} else if w.Kind == "DaemonSet" {
			replicas.Want = w.Status.DesiredNumberScheduled
		}
		n.Replicas = replicas
		if replicas.Want == 0 {
			n.Status, n.Reason = "stopped", "Scaled to zero"
			if w.Spec.Replicas != nil && w.Metadata.Generation == 1 && !w.Metadata.CreationTimestamp.IsZero() {
				n.Since = proto.Int64(w.Metadata.CreationTimestamp.UnixMilli())
			}
			return nil, kubeContainerStatus{}
		}
	}

	var chosen *kubeObject
	var worst kubeHealth
	var restarts uint32
	slices.SortFunc(w.pods, kubeNewest)
	for _, pod := range w.pods {
		if w.job != nil && pod.owner() != w.job.Metadata.UID {
			continue
		}
		h := pod.health(main)
		// A Job can keep failed attempts after a successful retry. Their
		// logs and exit codes belong to an earlier run.
		if chosen == nil || !isJob && h.rank() > worst.rank() {
			chosen, worst = pod, h
		}
		if n.Replicas != nil && h.status == "running" {
			n.Replicas.Ready++
		}
		restarts += h.restarts
		usage := stats[pod.Metadata.UID]
		if cpu := usage.CPU.UsageNanoCores; cpu != nil {
			n.Cpu = proto.Float64(n.GetCpu() + float64(*cpu)/1e7)
		}
		if mem := usage.Memory.WorkingSetBytes; mem != nil {
			n.Memory = proto.Uint64(n.GetMemory() + *mem)
		}
	}

	if chosen != nil {
		n.Restarts = &restarts
		n.Status, n.Reason, n.Cause, n.ExitCode = worst.status, worst.reason, worst.cause, worst.exit
		if !worst.at.IsZero() {
			n.Since = proto.Int64(worst.at.UnixMilli())
		}
	} else {
		n.Status = "starting"
	}
	if r := n.Replicas; r != nil && r.Ready < r.Want && (n.Status == "running" || n.Status == "starting") {
		n.Status = "starting"
		n.Reason = withMessage(fmt.Sprintf("%d of %d pods ready", r.Ready, r.Want), n.Reason)
		for _, cond := range w.Status.Conditions {
			if cond.Reason == "ProgressDeadlineExceeded" && cond.Status == "False" {
				n.Status, n.Cause = "unhealthy", "Rollout stalled"
				n.Reason = withMessage(n.Reason, cond.Message)
				if !cond.LastTransitionTime.IsZero() {
					n.Since = proto.Int64(cond.LastTransitionTime.UnixMilli())
				}
			}
		}
	}
	if isJob {
		w.jobStatus(n)
	}
	return chosen, worst.container
}

func (w *kubeWorkload) jobStatus(n *fleetgrpc.AppNode) {
	if w.job != nil {
		for _, cond := range w.job.Status.Conditions {
			if cond.Status == "True" {
				switch cond.Type {
				case "Complete":
					n.Status, n.Reason, n.Cause, n.ExitCode = "completed", "", "", proto.Int32(0)
				case "Failed":
					if n.Status != "failing" {
						n.Status, n.Reason = "failing", "Job failed"
					}
					n.Reason = withMessage(n.Reason, cond.Message)
				}
			}
		}
	} else if w.Kind == "CronJob" {
		n.Status, n.Reason = "stopped", "Waiting for its next run"
		if !w.Status.LastSuccessfulTime.IsZero() {
			n.Status, n.Reason, n.Since = "completed", "", proto.Int64(w.Status.LastSuccessfulTime.UnixMilli())
		}
	}
	if w.Spec.Suspend {
		n.Status, n.Reason = "stopped", "Suspended"
	}
}

type kubeHealth struct {
	status, reason, cause string
	exit                  *int32
	at                    time.Time
	container             kubeContainerStatus
	restarts              uint32
}

func (h kubeHealth) rank() int {
	switch h.status {
	case "failing":
		return 3
	case "starting":
		return 2
	case "running":
		return 1
	}
	return 0
}

var kubeMemoryLimit = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)([KMGTPE]i|[kMGTPEnum]|[eE][+-]?[0-9]+)?$`)

func (o *kubeObject) memoryLimit(name string) string {
	limit := o.Spec.Resources.Limits.Memory
	for _, c := range slices.Concat(o.Spec.Containers, o.Spec.InitContainers) {
		if c.Name == name && c.Resources.Limits.Memory != "" {
			limit = c.Resources.Limits.Memory
			break
		}
	}
	if m := kubeMemoryLimit.FindStringSubmatch(limit); m != nil && m[1] != "0" {
		return m[1] + " " + m[2] + "B"
	}
	return ""
}

func (o *kubeObject) health(main string) kubeHealth {
	st := o.Status
	h := kubeHealth{status: "starting", at: o.Metadata.CreationTimestamp}
	ready := len(st.ContainerStatuses) > 0
	var readiness string
	for _, s := range st.ContainerStatuses {
		ready = ready && s.Ready
		if s.Name == main {
			h.container = s
		}
	}
	for _, cond := range st.Conditions {
		if cond.Type == "Ready" {
			ready = cond.Status == "True"
			readiness = cond.Message
			if h.status != "failing" && !cond.LastTransitionTime.IsZero() {
				h.at = cond.LastTransitionTime
			}
		}
		if cond.Type == "PodScheduled" && cond.Reason == "Unschedulable" {
			h.status, h.reason, h.cause = "failing", withMessage("Unschedulable: no suitable node", cond.Message), "Cannot schedule"
			if !cond.LastTransitionTime.IsZero() {
				h.at = cond.LastTransitionTime
			}
		}
	}
	switch {
	case st.Phase == "Succeeded":
		h.status, h.exit = "completed", proto.Int32(0)
		if t := h.container.State.Terminated; t != nil {
			h.at = t.FinishedAt
		}
	case st.Phase == "Failed":
		h.status, h.reason = "failing", "Pod failed"
		if reason := display(st.Reason); reason != "" {
			h.reason += ": " + reason
		}
	case ready:
		h.status = "running"
	case h.status == "starting":
		h.reason = display(readiness)
	}

	// Prefer a failing primary container. Keep its reason, exit time
	// and log target together even if a sidecar also failed.
	var failure kubeHealth
	for _, s := range slices.Concat(st.InitContainerStatuses, st.ContainerStatuses) {
		h.restarts += s.RestartCount
		if failure.status != "" && s.Name != main {
			continue
		}
		f := kubeHealth{status: "failing", container: s, at: h.at}
		state := s.State
		t := state.Terminated
		if state.Waiting != nil {
			switch state.Waiting.Reason {
			case "CrashLoopBackOff":
				f.reason, f.cause = "The container keeps restarting", "Crash loop"
				t = s.LastState.Terminated
			case "ContainerCreating", "PodInitializing", "":
				if s.Name == main && h.status == "starting" {
					h.reason = withMessage(h.reason, state.Waiting.Message)
				}
				continue
			case "ImagePullBackOff", "ErrImagePull", "InvalidImageName":
				f.reason, f.cause = state.Waiting.Reason+": Kubernetes could not pull the image", "Image pull failed"
			default:
				f.reason, f.cause = "Kubernetes could not start the container", "Cannot start"
				if reason := display(state.Waiting.Reason); reason != "" {
					f.reason += ": " + reason
				}
			}
		} else if t == nil || (t.ExitCode == 0 && t.Reason != "OOMKilled") {
			continue
		} else if prev := s.LastState.Terminated; prev != nil && prev.ExitCode != 0 &&
			st.Phase == "Running" && (o.Spec.RestartPolicy == "Always" || o.Spec.RestartPolicy == "OnFailure") {
			// Some kubelets keep the latest termination in state during
			// backoff instead of reporting Waiting/CrashLoopBackOff.
			f.cause = "Crash loop"
		}
		if t != nil {
			f.at, f.exit = t.FinishedAt, &t.ExitCode
			reason := display(t.Reason)
			switch {
			case reason == "OOMKilled":
				f.reason, f.cause = exitReason(oomReason(o.memoryLimit(s.Name)), t.ExitCode), "Out of memory"
			case f.cause == "Crash loop":
				f.reason = exitReason(f.cause, t.ExitCode)
				if reason != "" {
					f.reason += " (" + reason + ")"
				}
			default:
				f.reason = exitReason(reason, t.ExitCode)
			}
		}
		f.reason = withRestarts(f.reason, s.RestartCount)
		if t != nil {
			f.reason = withMessage(f.reason, t.Message)
		}
		if state.Waiting != nil {
			f.reason = withMessage(f.reason, state.Waiting.Message)
		}
		failure = f
	}
	if failure.status != "" {
		failure.restarts = h.restarts
		h = failure
	}
	if st.Phase == "Failed" {
		h.reason = withMessage(h.reason, st.Message)
	}
	return h
}
