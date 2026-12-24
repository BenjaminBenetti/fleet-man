package server

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/dotfiles"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/flog"
	"github.com/BenjaminBenetti/fleet-man/internal/questions"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
	"github.com/BenjaminBenetti/fleet-man/internal/tui"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// workflowStageTimeout is how long a stage may take when its workflow sets no
// stage timeout of its own.
var workflowStageTimeout = envDurationDefault("FLEET_WORKFLOW_STAGE_TIMEOUT", fleet.DefaultWorkflowStageTimeout)

// stageTimeout is how long each stage of run r may take: its workflow's stage
// timeout as it is saved now, or as the run froze it when the workflow is
// gone, else the daemon's default. Raising it gives running stages the time.
func stageTimeout(st *state.State, r *workflowRun) time.Duration {
	minutes := r.Definition.StageTimeoutMinutes
	if f := st.Fleets[r.Fleet]; f != nil {
		if w, ok := fleet.FindWorkflow(f.Settings.Workflows, r.Workflow); ok {
			minutes = w.StageTimeoutMinutes
		}
	}
	if minutes > 0 {
		return time.Duration(minutes) * time.Minute
	}
	return workflowStageTimeout
}

// Each actor retains exclusive ownership of the journal. Slow backend work for
// ready peers happens concurrently, on visit copies, outside that ownership.
var workflowIO = make(chan struct{}, maxAutomationProbeConcurrency)

type workflowObservation struct {
	index     int
	visit     workflowVisit
	err       error
	questions []questions.Question
}

// visitShare is what a visit in a shared instance knows of the run's other
// visits there, read before the visits advance concurrently.
type visitShare struct {
	// creator creates the instance, or recovers it, for every visit there:
	// the first unfinished one. The others wait for it.
	creator bool
	// launched: a visit ran there, so the instance is not created again.
	launched bool
	// held: its creator waits on the workflow's memory limit.
	held bool
	// timeout is how long the stage may take (stageTimeout); 0 is the
	// daemon's default.
	timeout time.Duration
}

func (s *service) advanceWorkflow(r *workflowRun) (bool, error) {
	if err := stopRequested(r); err != nil {
		return false, err
	}
	s.noteWorkflowRun(r)
	// A start to try again does not hold up the run's other stages.
	retry, err := s.agentlessStages(r)
	if err != nil {
		return false, err
	}
	st, err := state.Load()
	if err != nil {
		return false, err
	}
	stopping, err := s.stopAwaitedRuns(r)
	if err != nil {
		return false, err
	}
	timeout := stageTimeout(st, r)
	launched := map[string]bool{}
	held := map[string]bool{}
	for _, v := range r.Visits {
		if v.Session != "" && v.Launched != nil {
			launched[v.Instance] = true
		}
		if v.Finished == nil && heldForMemory(v) {
			held[v.Instance] = true
		}
	}
	observations := make(chan workflowObservation, len(r.Visits))
	count := 0
	creators := map[string]bool{}
	for i, v := range r.Visits {
		if v.Instance == "" {
			// A notify or start stage's, done above.
			continue
		}
		inst := findInstance(st, r.Fleet, v.Instance)
		owned := inst != nil && inst.WorkflowRun == r.ID
		if v.Released && !owned {
			continue
		}
		// A finished visit's session ends while the run goes on; the instance
		// goes with the run, below.
		if v.Session != "" && v.Finished != nil && owned && (v.Released || r.Status != "running") {
			continue
		}
		share := visitShare{launched: launched[v.Instance], held: held[v.Instance], creator: v.Session != "" && v.Finished == nil && !creators[v.Instance], timeout: timeout}
		if share.creator {
			creators[v.Instance] = true
		}
		item := workflowObservation{index: i, visit: *v}
		count++
		go func() {
			select {
			case workflowIO <- struct{}{}:
				defer func() { <-workflowIO }()
			case <-s.bgCtx.Done():
				observations <- item
				return
			}
			if item.visit.Finished != nil {
				switch {
				case !owned:
					s.limiter().release(r.Fleet + "/" + item.visit.Instance)
					item.visit.Released = true
				case item.visit.Session != "":
					if item.err = s.stopVisitSession(inst, &item.visit); item.err == nil {
						item.visit.Released = true
					}
				case inst.Status != fleet.StatusDeleting || !s.jobs.destroyingInstance(r.Fleet, inst.Name):
					item.err = reapAutomationInstance(s, r.Fleet, item.visit.Instance)
				}
			} else {
				item.err = s.advanceVisit(r, &item, inst, share)
			}
			observations <- item
		}()
	}
	// Once the run is over, its shared instances go; their visits are released
	// above when the instance is.
	reaping := 0
	if r.Status != "running" {
		for _, name := range r.sharedInstances() {
			inst := findInstance(st, r.Fleet, name)
			if inst == nil || inst.WorkflowRun != r.ID {
				continue
			}
			reaping++
			if inst.Status != fleet.StatusDeleting || !s.jobs.destroyingInstance(r.Fleet, name) {
				if err := reapAutomationInstance(s, r.Fleet, name); err != nil {
					flog.Warn("workflow instance cleanup failed", "instance", name, "err", err)
				}
			}
		}
	}
	for range count {
		obs := <-observations
		v := r.Visits[obs.index]
		var said []workflowNotification
		if v.Finished == nil && r.Status == "running" && len(obs.questions) > 0 {
			obs.visit.Questions, said = r.recordQuestions(v, obs.questions, s.hub.questionSources)
		}
		if v.Finished != nil {
			if obs.err != nil {
				flog.Warn("workflow instance cleanup failed", "instance", v.Instance, "err", obs.err)
			}
			if !obs.visit.Released || v.Released {
				continue
			}
			v.Released = true
		} else if obs.err != nil {
			r.fail(v, obs.err)
		} else if obs.visit.Status == "published" {
			r.published(v, obs.visit.Output)
		} else {
			if len(said) == 0 && v.Status == obs.visit.Status && v.Waiting == obs.visit.Waiting &&
				v.QuestionContainerID == obs.visit.QuestionContainerID && slices.Equal(v.Questions, obs.visit.Questions) {
				continue
			}
			if heldForMemory(v) && !heldForMemory(&obs.visit) {
				// Held back by the memory limit until now: it starts now, and
				// so does its deadline.
				obs.visit.Started = time.Now().UTC()
			}
			*v = obs.visit
		}
		if err := r.save(); err != nil {
			return false, err
		}
		if len(said) > 0 {
			s.addWorkflowNotes(r.notes(said))
		}
	}
	return r.Status != "running" && count == 0 && reaping == 0 && !stopping, retry
}

func (s *service) advanceVisit(r *workflowRun, obs *workflowObservation, inst *fleet.Instance, share visitShare) error {
	v := &obs.visit
	v.Questions = nil // only a successful probe below can confirm a live question
	// A stage held back by its workflow's memory limit has not started.
	timeout := share.timeout
	if timeout <= 0 {
		timeout = workflowStageTimeout
	}
	if time.Since(v.Started) >= timeout && !heldForMemory(v) {
		return fmt.Errorf("stage deadline exceeded after %s (the workflow's stage timeout)", fleet.FormatTimeout(timeout))
	}
	if v.Session != "" {
		// Work done in a shared instance is not redone in another one.
		if inst == nil && share.launched {
			return fmt.Errorf("the run's instance %s is gone", v.Instance)
		}
		owned := inst != nil && inst.WorkflowRun == r.ID
		if !share.creator && (inst == nil || owned && (inst.Status == fleet.StatusDeleting || inst.Status == fleet.StatusFailed && interruptedCreate(inst))) {
			v.Waiting = "waiting for the run's instance " + v.Instance
			if inst == nil && share.held {
				v.Waiting = memoryWaitPrefix + ": the run's instance " + v.Instance + " waits for room"
			}
			return nil
		}
	}
	// The daemon marks unfinished provisioning jobs failed on startup. No stage
	// command could have run while the instance was creating. Journal the retry
	// before clearing its partial resources; restart will resume the same visit.
	if inst != nil && inst.WorkflowRun == r.ID && inst.Status == fleet.StatusFailed && interruptedCreate(inst) && v.Launched == nil && !share.launched {
		if v.Status != "recovering" {
			v.Status = "recovering"
			v.Waiting = "recovering interrupted provisioning"
			return nil
		}
		if err := reapAutomationInstance(s, r.Fleet, v.Instance); err != nil {
			v.Waiting = "recover interrupted create: " + err.Error()
		}
		return nil
	}
	if v.Status == "recovering" && inst != nil && inst.WorkflowRun == r.ID && inst.Status == fleet.StatusDeleting {
		if !s.jobs.destroyingInstance(r.Fleet, inst.Name) {
			if err := reapAutomationInstance(s, r.Fleet, inst.Name); err != nil {
				v.Waiting = err.Error()
			}
		}
		return nil
	}
	if v.Status == "recovering" && inst == nil {
		s.limiter().release(r.Fleet + "/" + v.Instance)
	}
	if (v.Status == "pending" || v.Status == "recovering") && inst == nil {
		why, err := s.createWorkflowInstance(r, v)
		if err != nil {
			return fmt.Errorf("create instance: %w", err)
		}
		v.Waiting = why
		if why == "" {
			now := time.Now().UTC()
			v.Created = &now
			v.Status = "creating"
		}
		return nil
	}
	if inst == nil {
		return fmt.Errorf("instance %s disappeared before publication", v.Instance)
	}
	if inst.WorkflowRun != r.ID {
		return fmt.Errorf("instance %s belongs to another run", v.Instance)
	}
	v.Waiting = ""
	switch inst.Status {
	case fleet.StatusCreating, fleet.StatusCloning:
		if inst.Backend == fleet.BackendKubernetes && automationCreateTimeout > 0 && time.Since(inst.CreatedAt) > automationCreateTimeout {
			return fmt.Errorf("create deadline exceeded")
		}
		v.Status = "creating"
		return nil
	case fleet.StatusRunning:
	default:
		return fmt.Errorf("instance %s is %s: %s", inst.Name, inst.Status, inst.Error)
	}
	if v.Status != "running" {
		if err := s.launchWorkflowVisit(r, v, inst); err != nil {
			return err
		}
		now := time.Now().UTC()
		v.Launched = &now
		v.Status = "running"
		v.QuestionContainerID = inst.ContainerID
		return nil
	}
	dir := workflowVisitDir(v)
	session := workflowVisitSession(v)
	if v.QuestionContainerID == "" {
		v.QuestionContainerID = inst.ContainerID
	}
	// Check the result after observing process exit to close the race between
	// the initial file check and publication immediately before exit.
	probe := fmt.Sprintf(`if [ -f %[1]s/output.json ]; then printf 'RESULT '; head -c 1048577 %[1]s/output.json
elif tmux has-session -t =%[2]s 2>/dev/null; then printf 'WAIT'
elif [ -f %[1]s/output.json ]; then printf 'RESULT '; head -c 1048577 %[1]s/output.json
else printf 'EXIT '; cat %[1]s/exit 2>/dev/null || true; fi`, dir, session)
	// Observe even a question answered immediately before publication. Only
	// metadata precedes the record separator; the result stays opaque here.
	var questionProbe string
	if inst.ContainerID != "" && v.QuestionContainerID == inst.ContainerID {
		questionProbe = s.hub.questionSources.VisitScript(dir, session)
	}
	if questionProbe != "" {
		probe = "(\n" + questionProbe + "\n) 2>/dev/null || :\nprintf '\\036'\n" + probe
	}
	out, err := s.hub.backendFor(inst).RunScript(inst.ContainerID, probe)
	if err != nil {
		v.Waiting = "result probe: " + err.Error()
		return nil
	}
	if questionProbe != "" {
		if reports, result, ok := strings.Cut(out, "\x1e"); ok {
			out = result
			obs.questions = s.hub.questionSources.Parse(reports)
		}
	}
	if out == "WAIT" {
		return nil
	}
	if strings.HasPrefix(out, "EXIT ") {
		return fmt.Errorf("agent exited before publishing its result (exit %s)", strings.TrimSpace(strings.TrimPrefix(out, "EXIT ")))
	}
	out, ok := strings.CutPrefix(out, "RESULT ")
	if !ok {
		return fmt.Errorf("unrecognized result probe response")
	}
	if len(out) > maxWebhookBodySize {
		return fmt.Errorf("published result exceeds 1 MiB")
	}
	v.Status = "published"
	v.Output = []byte(out)
	return nil
}

// A workflow waits in its persisted visit. Use the same limiter reservations as
// direct trigger runs so concurrent workflows and triggers share cluster capacity.
func (s *service) createWorkflowInstance(r *workflowRun, v *workflowVisit) (string, error) {
	// The workflow's memory limit first: held from its check through the
	// create, so the next check sees this instance.
	st, err := state.Load()
	if err != nil {
		return "", err
	}
	if limit := memoryLimit(st, r); limit > 0 {
		m := &s.workflowMemory
		m.mu.Lock()
		defer m.mu.Unlock()
		if why := s.memoryGateLocked(st, r, v, limit, time.Now()); why != "" {
			return why, nil
		}
	} else if heldForMemory(v) {
		s.dropMemoryWaiter(r, v)
	}
	ag := r.Agents[v.Agent]
	var reservation *queuedRun
	if ag.Backend == fleet.BackendKubernetes {
		l := s.limiter()
		l.mu.Lock()
		st, err := state.Load()
		if err != nil {
			l.mu.Unlock()
			return "", err
		}
		checks := s.runChecks()
		if why := refusal(checks, st, r.Fleet, ag); why != "" {
			l.mu.Unlock()
			return "", fmt.Errorf("%s", why)
		}
		l.seq++
		reservation = &queuedRun{id: l.seq, firing: r.firingID(), fleet: r.Fleet, trigger: r.triggerKey(), agent: ag.Name, cluster: ag.KubeCluster, def: ag}
		now := time.Now()
		if why, _ := l.waitLocked(checks, st, reservation, 0, nil, now); why != "" {
			l.mu.Unlock()
			return why, nil
		}
		l.reserveLocked(nil, reservation, now)
		l.mu.Unlock()
	}
	_, err = s.startCreateInstanceJobWith(automationCreateRequest(r.Fleet, v.Instance, ag), true, nil, r.ID)
	if reservation != nil {
		holder := ""
		if err == nil {
			holder = r.Fleet + "/" + v.Instance
		}
		s.limiter().started(reservation, holder)
		if status.Code(err) == codes.ResourceExhausted {
			return status.Convert(err).Message(), nil
		}
	}
	return "", err
}

// workflowVisitDir holds a visit's inputs, context and result in its instance.
func workflowVisitDir(v *workflowVisit) string {
	if v.Session == "" {
		return "/tmp/fleet-workflow-" + v.Instance
	}
	return "/tmp/fleet-workflow-" + v.Instance + "-" + v.Session
}

// workflowVisitSession is the tmux session a visit's agent runs in.
func workflowVisitSession(v *workflowVisit) string {
	if v.Session == "" {
		return tui.ResolveSessionName(v.Instance, "agent")
	}
	return tui.ResolveSessionName(v.Instance, v.Session)
}

// stopVisitSession ends a finished visit's session in the instance it shares
// with the rest of the run, and with it its agent: one that published waits
// for input there, and one the run went back past may still be at work.
func (s *service) stopVisitSession(inst *fleet.Instance, v *workflowVisit) error {
	if inst.Status != fleet.StatusRunning || inst.ContainerID == "" {
		// No session runs in an instance that is not running.
		return nil
	}
	script := fmt.Sprintf("tmux kill-session -t =%s 2>/dev/null; true", dotfiles.ShQuote(workflowVisitSession(v)))
	if out, err := s.hub.backendFor(inst).RunScript(inst.ContainerID, script); err != nil {
		return fmt.Errorf("end session %s: %w: %s", v.Session, err, strings.TrimSpace(out))
	}
	return nil
}

func (s *service) launchWorkflowVisit(r *workflowRun, v *workflowVisit, inst *fleet.Instance) error {
	b := s.hub.backendFor(inst)
	dir := workflowVisitDir(v)
	session := workflowVisitSession(v)
	prepare := fmt.Sprintf("umask 077; mkdir -p %s && if [ -d %s/claimed ] || tmux has-session -t =%s 2>/dev/null; then printf 'claimed'; fi", dir, dir, session)
	out, err := b.RunScript(inst.ContainerID, prepare)
	if err != nil {
		return fmt.Errorf("prepare input directory: %w: %s", err, out)
	}
	if out == "claimed" {
		return nil
	}
	data, err := json.Marshal(v.Inputs)
	if err != nil {
		return err
	}
	input := path.Join(dir, "input.json")
	output := path.Join(dir, "output.json")
	briefFile := path.Join(dir, "context.json")
	ag := r.Agents[v.Agent]
	prompt, brief := workflowVisitPrompt(r, v, input, output, briefFile)
	ctxData, err := json.Marshal(workflowContext{Workflow: r.Workflow, Stage: v.Stage, Agent: v.Agent, Round: v.Round, Input: input, Output: output, StageBrief: brief, Prompt: prompt})
	if err != nil {
		return err
	}
	if err := transferVisitFile(b, inst, input, data); err != nil {
		return fmt.Errorf("transfer declared inputs: %w", err)
	}
	if err := transferVisitFile(b, inst, briefFile, ctxData); err != nil {
		return fmt.Errorf("transfer stage context: %w", err)
	}

	work, err := b.ExecCommandQuiet(inst.WorkspaceDir, []string{"pwd"}).Cmd.Output()
	cwd := strings.TrimSpace(string(work))
	if err != nil || !path.IsAbs(cwd) || strings.ContainsRune(cwd, '\n') {
		return fmt.Errorf("could not resolve instance working directory: %v", err)
	}
	command := fleet.SubstituteAgentCommand(ag.Command, prompt, ag.SystemPrompt)
	// Claim inside the session, before user code, to survive daemon loss on
	// either side of new-session. A claimed command is never launched twice.
	wrapper := fmt.Sprintf("mkdir %s/claimed || exit; cd %s || exit; export FLEET_WORKFLOW_INPUT=%s FLEET_WORKFLOW_OUTPUT=%s FLEET_WORKFLOW_CONTEXT=%s; ( %s\n ); echo $? > %s/exit", dir, dotfiles.ShQuote(cwd), input, output, briefFile, command, dir)
	if n := len(wrapper); n > maxWorkflowLaunch {
		return fmt.Errorf("the stage's launch command is %d bytes and tmux takes about %d: shorten this stage's instructions, its decision's meanings, the trigger's prompt or the agent's system prompt", n, maxWorkflowLaunch)
	}
	script := buildAgentLaunchScript(session, wrapper)
	if out, err := b.RunScript(inst.ContainerID, script); err != nil {
		return fmt.Errorf("launch stage: %w: %s", err, strings.TrimSpace(out))
	}
	return nil
}

// tmux refuses a new-session command of more than about 16 KiB.
const maxWorkflowLaunch = 15000

// workflowContext is context.json: what a visit is told, for agent commands
// that do not take ${PROMPT}. The named inputs stay in input.json.
type workflowContext struct {
	Workflow string `json:"workflow"`
	Stage    string `json:"stage"`
	Agent    string `json:"agent"`
	Round    int    `json:"round"`
	Input    string `json:"input"`
	Output   string `json:"output"`
	fleet.StageBrief
	// Prompt is the whole task given as ${PROMPT}.
	Prompt string `json:"prompt"`
}

// workflowVisitPrompt is the task of a visit: the trigger's prompt, where its
// inputs are and its result goes, then the stage's own instructions and, for
// a stage whose result decides, the cases and what each does. Everything comes
// from the run's frozen definition; the agent's system prompt is apart.
func workflowVisitPrompt(r *workflowRun, v *workflowVisit, input, output, briefFile string) (string, fleet.StageBrief) {
	prompt := fmt.Sprintf("%s\nWorkflow %q, stage %q, round %d. Read your named inputs at %s. Write one complete JSON object to a temporary sibling of %s and publish it by atomic rename.", r.Prompt, r.Workflow, v.Stage, v.Round, input, output)
	brief := r.Definition.Brief(v.Stage)
	if text := brief.Text(); text != "" {
		prompt += "\n\n" + text + "\n\n(" + briefFile + " holds these instructions as JSON.)"
	}
	return prompt, brief
}

// transferVisitFile puts data at file in the instance. Some copy backends
// interpret a directory as a destination folder. Check both the path type and
// the delivered bytes before starting any user code.
func transferVisitFile(b backend.Backend, inst *fleet.Instance, file string, data []byte) error {
	if err := writeAutomationEventFile(inst, file+".tmp", data); err != nil {
		return err
	}
	verify := fmt.Sprintf(`set -e
 test -f %[1]s.tmp && test ! -L %[1]s.tmp || exit 1
 test ! -d %[1]s && test ! -L %[1]s || exit 1
 mv -f %[1]s.tmp %[1]s
 printf '%%s  %%s\n' '%[2]x' '%[1]s' | sha256sum -c -`, file, sha256.Sum256(data))
	if out, err := b.RunScript(inst.ContainerID, verify); err != nil {
		return fmt.Errorf("could not verify %s: %w: %s", path.Base(file), err, strings.TrimSpace(out))
	}
	return nil
}
