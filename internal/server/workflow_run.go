package server

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/atomicfile"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/flog"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// The journal owns the immutable definition and agent snapshot. Current points
// into the append-only visit history, so returning invalidates only descendants.
type workflowRun struct {
	ID         string                 `json:"id"`
	Fleet      string                 `json:"fleet"`
	Workflow   string                 `json:"workflow"`
	Trigger    string                 `json:"trigger,omitempty"`
	Prompt     string                 `json:"prompt,omitempty"`
	Status     string                 `json:"status"`
	Started    time.Time              `json:"started"`
	Finished   *time.Time             `json:"finished,omitempty"`
	Round      int                    `json:"round"`
	Payload    json.RawMessage        `json:"trigger_payload"`
	Definition fleet.Workflow         `json:"definition"`
	Agents     map[string]fleet.Agent `json:"agents"`
	Current    map[string]int         `json:"current"`
	Returns    map[string]int32       `json:"returns"`
	Visits     []*workflowVisit       `json:"visits"`
	Failure    string                 `json:"failure,omitempty"`
	Result     json.RawMessage        `json:"result,omitempty"`
	// SharedInstance runs every visit in one instance per deploy target, each
	// in a session of its own (workflowVisit.Session). A run started before
	// workflows shared instances has none: each visit has an instance.
	SharedInstance bool `json:"shared_instance,omitempty"`
	// Notifications include notify-stage messages and reported question episodes.
	Notifications []workflowNotification `json:"notifications,omitempty"`
	// StartedBy is the start stage that started this run, if one did.
	StartedBy *workflowStarter `json:"started_by,omitempty"`
	// Depth counts the runs that started each other up to this one: 1 is a run
	// no other run started.
	Depth int `json:"depth,omitempty"`
}

type workflowVisit struct {
	Stage    string                     `json:"stage"`
	Agent    string                     `json:"agent"`
	Round    int                        `json:"round"`
	Instance string                     `json:"instance"`
	Status   string                     `json:"status"`
	Started  time.Time                  `json:"started"`
	Created  *time.Time                 `json:"created,omitempty"`
	Launched *time.Time                 `json:"launched,omitempty"`
	Finished *time.Time                 `json:"finished,omitempty"`
	Inputs   map[string]json.RawMessage `json:"inputs"`
	Output   json.RawMessage            `json:"output,omitempty"`
	Decision string                     `json:"decision,omitempty"`
	Error    string                     `json:"error,omitempty"`
	Waiting  string                     `json:"waiting,omitempty"`
	Released bool                       `json:"released,omitempty"`
	// Session is the visit's tmux session group in the instance it shares with
	// the run's other visits. Empty: the instance is the visit's own, and its
	// agent runs in "agent". Released means its session was ended.
	Session string `json:"session,omitempty"`
	// Container at launch (or first observation after an upgrade). Questions
	// from a replacement container cannot be attributed to this visit.
	QuestionContainerID string             `json:"question_container_id,omitempty"`
	Questions           []workflowQuestion `json:"questions,omitempty"`
	// StartedRun is the run that a start stage's visit waits for or waited for.
	// Released then means that run is over, or was never started.
	StartedRun string `json:"started_run,omitempty"`
}

func workflowDir() string { return filepath.Join(state.FleetDir(), "automation", "workflows") }
func (r *workflowRun) save() error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(workflowDir(), r.ID+".json"), b, 0600)
}

func readWorkflowRun(id string) (*workflowRun, error) {
	if b, err := hex.DecodeString(id); err != nil || len(b) != 12 {
		return nil, status.Error(codes.InvalidArgument, "invalid workflow run id")
	}
	b, err := os.ReadFile(filepath.Join(workflowDir(), id+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, status.Error(codes.NotFound, "workflow run not found")
	}
	if err != nil {
		return nil, err
	}
	var r workflowRun
	if err = json.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	// A run from before start stages was started by no other.
	r.Depth = max(r.Depth, 1)
	return &r, nil
}

func workflowIDs() ([]string, error) {
	entries, err := os.ReadDir(workflowDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		if id, ok := strings.CutSuffix(e.Name(), ".json"); ok {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (s *service) StartWorkflow(_ context.Context, req *fleetgrpc.StartWorkflowRequest) (*fleetgrpc.StartWorkflowReply, error) {
	id, err := s.startWorkflow(req.GetFleet(), req.GetWorkflow(), "", "", req.GetInputJson())
	if err != nil {
		return nil, err
	}
	return &fleetgrpc.StartWorkflowReply{RunId: id}, nil
}

// startWorkflow starts a run that no other run started, and returns its ID.
func (s *service) startWorkflow(fleetName, name, trigger, prompt string, input []byte) (string, error) {
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	r := &workflowRun{ID: hex.EncodeToString(nonce[:]), Fleet: fleetName, Workflow: name, Trigger: trigger, Prompt: prompt, Payload: input, Depth: 1}
	if err := s.startWorkflowRun(r); err != nil {
		return "", err
	}
	return r.ID, nil
}

// startWorkflowRun starts r, which says its ID, its fleet and workflow, its
// payload and what started it: the rest is filled in from the workflow as it is
// saved now. InvalidArgument and NotFound mean it cannot be started as asked.
func (s *service) startWorkflowRun(r *workflowRun) error {
	if !json.Valid(r.Payload) || len(r.Payload) > maxWebhookBodySize {
		return status.Error(codes.InvalidArgument, "input must be valid JSON of at most 1 MiB")
	}
	st, err := state.Load()
	if err != nil {
		return err
	}
	f := st.Fleets[r.Fleet]
	if f == nil {
		return status.Errorf(codes.NotFound, "fleet %q not found", r.Fleet)
	}
	w, ok := fleet.FindWorkflow(f.Settings.Workflows, r.Workflow)
	if !ok {
		return status.Errorf(codes.NotFound, "workflow %q not found", r.Workflow)
	}
	if err := w.Validate(f.Settings.Agents); err != nil {
		return status.Error(codes.InvalidArgument, err.Error())
	}
	r.Status, r.Started, r.Round = "running", time.Now().UTC(), 1
	r.Definition, r.SharedInstance = w, !w.InstancePerStage
	r.Agents, r.Current, r.Returns = map[string]fleet.Agent{}, map[string]int{}, map[string]int32{}
	for _, stage := range w.Stages {
		if stage.Agentless() {
			continue
		}
		a, _ := fleet.FindAgent(f.Settings.Agents, stage.Agent)
		r.Agents[a.Name] = a
	}
	if err := os.MkdirAll(workflowDir(), 0700); err != nil {
		return err
	}
	r.ready("", nil)
	if err := r.save(); err != nil {
		return err
	}
	s.noteWorkflowRun(r)
	s.trackWorkflow(r.ID)
	return nil
}

func (s *service) GetWorkflowRun(req *fleetgrpc.GetWorkflowRunRequest, stream fleetgrpc.FleetService_GetWorkflowRunServer) error {
	r, err := readWorkflowRun(req.GetRunId())
	if err != nil {
		return err
	}
	if req.GetFleet() != r.Fleet {
		return status.Error(codes.NotFound, "workflow run not found in fleet")
	}
	// Expose waiting producers even when their consumer has no visit yet.
	pending := map[string][]string{}
	skipped := r.skippedStages()
	for id, stage := range r.Definition.Stages {
		if _, ok := r.Current[id]; ok || slices.Contains(skipped, id) {
			continue
		}
		for k, ref := range stage.Inputs {
			if _, ok := r.resolve(ref); ok {
				continue
			}
			// A skipped stage's result is not waited for.
			if src, ok := fleet.WorkflowSource(ref, "stages"); !ok || !slices.Contains(skipped, src) {
				pending[id] = append(pending[id], k)
			}
		}
		if guards := r.Definition.Guards(id); len(guards) > 0 && !r.chosen(id) {
			var ds []string
			for _, g := range guards {
				ds = append(ds, g.Decision)
			}
			pending[id] = append(pending[id], "decision "+strings.Join(ds, " or "))
		}
		slices.Sort(pending[id])
	}
	b, err := json.Marshal(struct {
		*workflowRun
		Agents  any                 `json:"agents,omitempty"`
		Pending map[string][]string `json:"pending_inputs"`
		Skipped []string            `json:"skipped,omitempty"`
	}{workflowRun: r, Pending: pending, Skipped: skipped})
	if err != nil {
		return err
	}
	// Each stream carries one atomic journal snapshot. Keep each message well
	// below the transport limit even when inputs recur throughout a long run.
	for len(b) > 0 {
		n := min(len(b), 256<<10)
		if err := stream.Send(&fleetgrpc.GetWorkflowRunReply{RunJson: b[:n]}); err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}

// StopWorkflowRun stops a running run. Only the run's actor writes its
// journal, so this leaves a stop request beside it for the actor's next pass
// (stopRequested), and waits a little for the actor to act on it.
func (s *service) StopWorkflowRun(ctx context.Context, req *fleetgrpc.StopWorkflowRunRequest) (*fleetgrpc.StopWorkflowRunReply, error) {
	r, err := readWorkflowRun(req.GetRunId())
	if err != nil {
		return nil, err
	}
	if req.GetFleet() != r.Fleet {
		return nil, status.Error(codes.NotFound, "workflow run not found in fleet")
	}
	if r.Status != "running" {
		return &fleetgrpc.StopWorkflowRunReply{Status: r.Status}, nil
	}
	if err := atomicfile.Write(workflowStopPath(r.ID), []byte("stop\n"), 0600); err != nil {
		return nil, err
	}
	s.trackWorkflow(r.ID)
	wait, cancel := context.WithTimeout(ctx, workflowStopWait)
	defer cancel()
	for {
		select {
		case <-wait.Done():
			return &fleetgrpc.StopWorkflowRunReply{Status: "stopping"}, nil
		case <-time.After(100 * time.Millisecond):
		}
		if now, err := readWorkflowRun(r.ID); err == nil && now.Status != "running" {
			// Gone once the actor took it; left when the run ended on its own
			// first, and its actor is done with it.
			_ = os.Remove(workflowStopPath(r.ID))
			return &fleetgrpc.StopWorkflowRunReply{Status: now.Status}, nil
		}
	}
}

// workflowStopWait is how long StopWorkflowRun waits for the run's actor.
var workflowStopWait = 5 * time.Second

// workflowStopPath is where a stop request for run id waits for its actor.
func workflowStopPath(id string) string { return filepath.Join(workflowDir(), id+".stop") }

// stopRequested applies a stop request to run r, once: a running run stops,
// and the request goes once the journal has it.
func stopRequested(r *workflowRun) error {
	if _, err := os.Stat(workflowStopPath(r.ID)); err != nil {
		return nil
	}
	if r.Status == "running" {
		r.end("stopped")
		if err := r.save(); err != nil {
			return err
		}
	}
	if err := os.Remove(workflowStopPath(r.ID)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s *service) ListWorkflowRuns(_ context.Context, req *fleetgrpc.ListWorkflowRunsRequest) (*fleetgrpc.ListWorkflowRunsReply, error) {
	ids, err := workflowIDs()
	if err != nil {
		return nil, err
	}
	out := &fleetgrpc.ListWorkflowRunsReply{}
	for _, id := range ids {
		r, err := readWorkflowRun(id)
		if err != nil {
			return nil, err
		}
		if (req.GetFleet() == "" || r.Fleet == req.GetFleet()) && (req.GetWorkflow() == "" || r.Workflow == req.GetWorkflow()) {
			out.Runs = append(out.Runs, r.summary())
		}
	}
	slices.SortFunc(out.Runs, func(a, b *fleetgrpc.WorkflowRunSummary) int { return strings.Compare(b.Started, a.Started) })
	return out, nil
}

func (r *workflowRun) summary() *fleetgrpc.WorkflowRunSummary {
	s := &fleetgrpc.WorkflowRunSummary{RunId: r.ID, Fleet: r.Fleet, Workflow: r.Workflow, Status: r.Status, Started: r.Started.Format(time.RFC3339Nano), Failure: r.Failure, Notifications: int32(len(r.Notifications))}
	if r.Finished != nil {
		s.Finished = r.Finished.Format(time.RFC3339Nano)
		return s
	}
	for _, v := range r.Visits {
		switch v.Status {
		case "succeeded", "failed", "cancelled":
		default:
			s.Stages = append(s.Stages, v.Stage)
			s.WaitingForUser = s.WaitingForUser || len(v.Questions) > 0
			if heldForMemory(v) && s.Waiting == "" {
				s.Waiting = v.Waiting
			}
		}
	}
	slices.Sort(s.Stages)
	s.Stages = slices.Compact(s.Stages)
	return s
}

func (r *workflowRun) resolve(ref string) (json.RawMessage, bool) {
	if ref == "run.trigger_payload" {
		return r.Payload, true
	}
	src, _ := fleet.WorkflowSource(ref, "stages")
	i, ok := r.Current[src]
	if !ok || r.Visits[i].Status != "succeeded" {
		return nil, false
	}
	return r.Visits[i].Output, true
}

func (r *workflowRun) ready(target string, feedback map[string]json.RawMessage) {
	for _, id := range slices.Sorted(maps.Keys(r.Definition.Stages)) {
		if _, ok := r.Current[id]; ok {
			continue
		}
		if r.skipped(id) || !r.chosen(id) {
			continue
		}
		stage := r.Definition.Stages[id]
		inputs := map[string]json.RawMessage{}
		waiting := false
		for k, ref := range stage.Inputs {
			if value, ok := r.resolve(ref); ok {
				inputs[k] = value
			} else if src, ok := fleet.WorkflowSource(ref, "stages"); !ok || !r.skipped(src) {
				waiting = true
			}
			// A skipped stage's result is left out: a stage that reads several
			// branches runs with those that ran.
		}
		if waiting {
			continue
		}
		if id == target {
			maps.Copy(inputs, feedback)
		}
		n := len(r.Visits)
		v := &workflowVisit{Stage: id, Agent: stage.Agent, Round: r.Round, Instance: fmt.Sprintf("wf-%s-%d", r.ID, n+1), Status: "pending", Inputs: inputs, Started: time.Now().UTC()}
		if stage.Agentless() {
			// It runs nowhere: the run's actor does it (agentlessStages).
			v.Instance = ""
		} else if r.SharedInstance {
			// A stage runs once a round, so its session is the stage's that round.
			v.Instance, v.Session = r.sharedInstance(stage.Agent), fmt.Sprintf("%s-%d", id, r.Round)
		}
		r.Visits = append(r.Visits, v)
		r.Current[id] = n
	}
}

// sharedInstance is the instance the run's visits by agent share: the one
// already used on that agent's deploy target, else a new one, wf-<run> for the
// first target and wf-<run>-t<k> for the k-th.
func (r *workflowRun) sharedInstance(agent string) string {
	target := r.Agents[agent].DeployTarget()
	var names []string
	for _, v := range r.Visits {
		if v.Session == "" {
			continue
		}
		if r.Agents[v.Agent].DeployTarget() == target {
			return v.Instance
		}
		if !slices.Contains(names, v.Instance) {
			names = append(names, v.Instance)
		}
	}
	if len(names) == 0 {
		return "wf-" + r.ID
	}
	return fmt.Sprintf("wf-%s-t%d", r.ID, len(names)+1)
}

// sharedInstances are the instances the run's visits share, in the order
// they were first needed.
func (r *workflowRun) sharedInstances() []string {
	var names []string
	for _, v := range r.Visits {
		if v.Session != "" && !slices.Contains(names, v.Instance) {
			names = append(names, v.Instance)
		}
	}
	return names
}

// admitter is the visit whose create made a shared instance, and so holds its
// slot on a cluster: the last one that created it, else its first visit.
func (r *workflowRun) admitter(instance string) *workflowVisit {
	var first, made *workflowVisit
	for _, v := range r.Visits {
		if v.Instance != instance {
			continue
		}
		if first == nil {
			first = v
		}
		if v.Created != nil {
			made = v
		}
	}
	if made != nil {
		return made
	}
	return first
}

// decided is the case a decision took this round, if its stage published.
func (r *workflowRun) decided(decision string) (string, bool) {
	i, ok := r.Current[r.Definition.Decisions[decision].From]
	if !ok || r.Visits[i].Status != "succeeded" {
		return "", false
	}
	return r.Visits[i].Decision, true
}

// chosen reports whether the decision leading to a stage, if any, took one of
// the cases that lead there this round.
// chosen says whether a stage may run as far as decisions go: no decision
// leads to it, or one of those that do chose it.
func (r *workflowRun) chosen(id string) bool {
	guards := r.Definition.Guards(id)
	for _, g := range guards {
		if value, ok := r.decided(g.Decision); ok && slices.Contains(g.Cases, value) {
			return true
		}
	}
	return len(guards) == 0
}

// skipped reports a stage that will not run this round. It is neither started
// nor waited for, and a stage that reads it goes without its result.
func (r *workflowRun) skipped(id string) bool {
	return r.skippedIn(id, map[string]bool{})
}

// skippedIn says whether the stage will not run this round: the decisions
// that lead to it all chose otherwise, or their stages were skipped; or it
// reads the results of stages and every one of them was skipped. memo holds
// the stages known, in progress false.
func (r *workflowRun) skippedIn(id string, memo map[string]bool) bool {
	if known, ok := memo[id]; ok {
		return known
	}
	memo[id] = false
	out := func() bool {
		if guards := r.Definition.Guards(id); len(guards) > 0 {
			open := false
			for _, g := range guards {
				value, decided := r.decided(g.Decision)
				if decided && slices.Contains(g.Cases, value) || !decided && !r.skippedIn(r.Definition.Decisions[g.Decision].From, memo) {
					open = true
				}
			}
			if !open {
				return true
			}
		}
		// The trigger payload is always there: only the stages it reads count.
		reads := false
		for _, ref := range r.Definition.Stages[id].Inputs {
			if src, ok := fleet.WorkflowSource(ref, "stages"); ok {
				if !r.skippedIn(src, memo) {
					return false
				}
				reads = true
			}
		}
		return reads
	}()
	memo[id] = out
	return out
}

// skippedStages lists the stages that cannot run this round.
func (r *workflowRun) skippedStages() []string {
	var out []string
	for _, id := range slices.Sorted(maps.Keys(r.Definition.Stages)) {
		if _, ok := r.Current[id]; !ok && r.skipped(id) {
			out = append(out, id)
		}
	}
	return out
}

func (r *workflowRun) finish(outcome string, v *workflowVisit) {
	r.end(outcome)
	r.Result = v.Output
	if len(r.Definition.Returns) == 0 {
		return
	}
	returned := map[string]json.RawMessage{}
	for k, ref := range r.Definition.Returns {
		if value, ok := r.resolve(ref); ok {
			returned[k] = value
		}
	}
	b, err := json.Marshal(returned)
	if err != nil {
		// Every value is JSON that was read before.
		flog.Warn("workflow result", "run", r.ID, "err", err)
		return
	}
	r.Result = b
}

// end ends the run with outcome and cancels its unfinished visits. The
// actor's next passes end their agents' sessions and destroy the run's
// instances.
func (r *workflowRun) end(outcome string) {
	now := time.Now().UTC()
	r.Finished = &now
	r.Status = outcome
	for _, v := range r.Visits {
		if v.Finished == nil {
			v.Status = "cancelled"
			v.Finished = &now
			v.Questions = nil
			v.Waiting = ""
		}
	}
}

func (r *workflowRun) fail(v *workflowVisit, err error) {
	now := time.Now().UTC()
	v.Status = "failed"
	v.Questions = nil
	v.Error = err.Error()
	v.Finished = &now
	r.Failure = fmt.Sprintf("stage %s (round %d): %v", v.Stage, v.Round, err)
	r.finish("failed", v)
}

func (r *workflowRun) published(v *workflowVisit, data []byte) {
	// A result is taken once: a replayed publication changes nothing.
	if v.Finished != nil || r.Status != "running" {
		return
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil || obj == nil {
		r.fail(v, fmt.Errorf("result must be a JSON object"))
		return
	}
	v.Output = json.RawMessage(data)
	v.Status = "succeeded"
	v.Questions = nil
	now := time.Now().UTC()
	v.Finished = &now
	stage := r.Definition.Stages[v.Stage]
	if b := stage.Back; b != nil {
		// It goes back every time; once it went back as often as it may, the
		// run ends, or goes on past it.
		key := v.Stage + ".back"
		if b.OnLimit != fleet.BackContinue || r.Returns[key] < int32(b.MaxReturns) {
			r.goBack(v, key, fleet.WorkflowRoute{ReturnTo: b.To, MaxReturns: b.MaxReturns, OnLimit: b.OnLimit})
			return
		}
	}
	if stage.SwitchOn != "" {
		var value = json.RawMessage(data)
		for _, field := range strings.Split(strings.TrimPrefix(stage.SwitchOn, "output."), ".") {
			obj = nil
			_ = json.Unmarshal(value, &obj)
			value = obj[field]
		}
		err := json.Unmarshal(value, &v.Decision)
		route, ok := stage.Routes[v.Decision]
		if err != nil || !ok {
			r.fail(v, fmt.Errorf("no matching route for %s (%s)", stage.SwitchOn, string(value)))
			return
		}
		if route.Finish != "" {
			r.finish(route.Finish, v)
			return
		}
		r.goBack(v, v.Stage+"."+v.Decision, route)
		return
	}
	if id, d, ok := r.Definition.DecisionAfter(v.Stage); ok {
		// Nothing after this stage starts before its decision is known to be valid.
		value, err := fleet.DecisionValue(data, d.Field)
		c, known := d.Cases[value]
		if err == nil && !known {
			err = fmt.Errorf("%q is not one of its cases", value)
		}
		if err != nil {
			cases := slices.Sorted(maps.Keys(d.Cases))
			r.fail(v, fmt.Errorf("decision %s on field %q: %v; expected one of %q", id, d.Field, err, cases))
			return
		}
		v.Decision = value
		switch {
		case c.Finish != "":
			r.finish(c.Finish, v)
			return
		case c.ReturnTo != "":
			r.goBack(v, id+"."+value, fleet.WorkflowRoute{ReturnTo: c.ReturnTo, MaxReturns: c.MaxReturns, OnLimit: c.OnLimit})
			return
		}
	}
	r.ready("", nil)
	for id := range r.Definition.Stages {
		if r.skipped(id) {
			continue
		}
		i, ok := r.Current[id]
		if !ok || r.Visits[i].Status != "succeeded" {
			return
		}
	}
	r.finish("succeeded", v)
}

// goBack sends the run back to an earlier stage for another round, or ends
// it once the return counted under key reached its limit.
func (r *workflowRun) goBack(v *workflowVisit, key string, route fleet.WorkflowRoute) {
	if r.Returns[key] >= int32(route.MaxReturns) {
		r.finish(route.OnLimit, v)
		return
	}
	r.Returns[key]++
	// What ran this round goes back. A stage that did not, one after the
	// stage that decided, say, has nothing to hand over: its input is left out.
	feedback := map[string]json.RawMessage{}
	for k, ref := range r.Definition.Stages[route.ReturnTo].ReturnInputs {
		src, _ := fleet.WorkflowSource(ref, "previous")
		if i, ok := r.Current[src]; ok && r.Visits[i].Status == "succeeded" {
			feedback[k] = r.Visits[i].Output
		}
	}
	now := time.Now().UTC()
	for id, i := range r.Current {
		if r.Definition.Ancestors(id)[route.ReturnTo] {
			if old := r.Visits[i]; old.Finished == nil {
				old.Status = "cancelled"
				old.Finished = &now
				old.Questions = nil
				old.Waiting = ""
			}
			delete(r.Current, id)
		}
	}
	r.Round++
	r.ready(route.ReturnTo, feedback)
}

// One actor reconciles each journal. Every dispatch is recorded before creating
// its named instance. Recovery checks that instance and its in-container claim.
func (s *service) trackWorkflow(id string) {
	s.workflowMu.Lock()
	if s.workflowWorkers == nil {
		s.workflowWorkers = map[string]bool{}
	}
	if s.workflowWorkers[id] {
		s.workflowMu.Unlock()
		return
	}
	s.workflowWorkers[id] = true
	s.workflowMu.Unlock()
	go func() {
		defer func() { s.workflowMu.Lock(); delete(s.workflowWorkers, id); s.workflowMu.Unlock() }()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for s.bgCtx.Err() == nil {
			r, err := readWorkflowRun(id)
			if err == nil {
				var done bool
				done, err = s.advanceWorkflow(r)
				if done && err == nil {
					return
				}
			}
			if err != nil {
				flog.Warn("workflow reconciliation failed", "run", id, "err", err)
			}
			select {
			case <-ticker.C:
			case <-s.bgCtx.Done():
				return
			}
		}
	}()
}

func (s *service) restoreWorkflows() {
	ids, err := workflowIDs()
	if err != nil {
		flog.Warn("workflow restore failed", "err", err)
		return
	}
	st, err := state.Load()
	if err != nil {
		flog.Warn("workflow instance restore failed", "err", err)
		return
	}
	var active []string
	var notes []*fleetgrpc.WorkflowNotification
	for _, id := range ids {
		r, err := readWorkflowRun(id)
		if err != nil {
			flog.Warn("workflow journal unreadable", "run", id, "err", err)
			continue
		}
		notes = append(notes, r.notes(r.Notifications)...)
		// Its instances count toward its workflow's memory limit.
		s.noteWorkflowRun(r)
		needed := r.Status == "running"
		for _, v := range r.Visits {
			if v.Instance == "" {
				// A notify or start stage's: it holds nothing, but the run it
				// waited for may be left to stop.
				needed = needed || r.awaits(v) && !v.Released
				continue
			}
			inst := findInstance(st, r.Fleet, v.Instance)
			held := inst != nil && inst.WorkflowRun == r.ID
			if !v.Released || held {
				needed = true
			}
			// A shared instance holds one slot, its creator's.
			if v.Session != "" && r.admitter(v.Instance) != v {
				continue
			}
			if ag := r.Agents[v.Agent]; ag.Backend == fleet.BackendKubernetes {
				created := v.Created
				if held {
					created = &inst.CreatedAt
				}
				// A crash can leave the visit pending after its owned instance record
				// exists. Restore its slot and the firing interval from that record.
				s.limiter().restoreWorkflowAdmission(r, v, ag, held, created)
			}
		}
		if needed {
			active = append(active, id)
		}
	}
	s.setWorkflowNotes(notes)
	for _, id := range active {
		s.trackWorkflow(id)
	}
}

func (s *service) startTriggeredWorkflow(p *firingPlan, ev *triggerEvent, log string, now time.Time) {
	payload := ev.payload()
	if !json.Valid(payload) {
		payload, _ = json.Marshal(string(payload))
	}
	id, err := s.startWorkflow(p.fleet, p.trigger.Workflow, p.trigger.Name, p.trigger.Prompt, payload)
	message := "started workflow run " + id
	if err != nil {
		message = "failed to start workflow: " + err.Error()
	}
	appendTriggerOutcome(p.fleet, p.trigger.Name, log, now, p.trigger.Workflow, message)
}

func (r *workflowRun) firingID() uint64 {
	nonce, _ := hex.DecodeString(r.ID)
	return binary.BigEndian.Uint64(nonce)
}
func (r *workflowRun) triggerKey() string {
	if r.Trigger != "" {
		return r.Trigger
	}
	// A manual run and a trigger can have the same user-facing name.
	return "workflow\x00" + r.Workflow
}
func (l *automationLimiter) restoreWorkflowAdmission(r *workflowRun, v *workflowVisit, ag fleet.Agent, held bool, created *time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if held {
		l.holdLocked(agentKey(r.Fleet, v.Agent), r.Fleet+"/"+v.Instance)
	}
	if created != nil {
		key := startKey(r.Fleet, r.triggerKey(), ag.KubeCluster)
		if l.starts[key].at.Before(*created) {
			l.starts[key] = startMark{at: *created, firing: r.firingID()}
		}
	}
}
