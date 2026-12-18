package server

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/agentdetect"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
)

func scheduleFleet(triggers []fleet.Trigger, agents []fleet.Agent) map[string]*fleet.Fleet {
	return map[string]*fleet.Fleet{
		"alpha": {Name: "alpha", Settings: fleet.FleetSettings{Triggers: triggers, Agents: agents}},
	}
}

func TestCreateAutomationInstanceMarksAutomated(t *testing.T) {
	// The real scheduler create path must persist Automated=true so the TUI can
	// badge the instance. Stub the async provisioning job to a no-op so only the
	// synchronous record creation is under test.
	isolateFleetDir(t)
	if err := state.Save(&state.State{Fleets: map[string]*fleet.Fleet{
		"alpha": {Name: "alpha"},
	}}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	orig := jobRunCreate
	jobRunCreate = func(context.Context, string, string, string, string, bool, fleet.BackendType) error { return nil }
	defer func() { jobRunCreate = orig }()

	s, _, cleanup := newTestServer(t)
	defer cleanup()

	name, err := createAutomationInstance(s, "alpha", fleet.Agent{Name: "builder", Backend: fleet.BackendDevcontainer}, time.Now())
	if err != nil {
		t.Fatalf("createAutomationInstance: %v", err)
	}
	// The scheduler starts a detached job. Join it before restoring the seam
	// or removing HOME; either could otherwise race the provisioning goroutine.
	defer func() {
		deadline := time.After(5 * time.Second)
		for len(s.jobs.summaries()) > 0 {
			select {
			case <-deadline:
				t.Error("automation create job did not finish")
				return
			case <-time.After(time.Millisecond):
			}
		}
	}()

	st, _ := state.Load()
	inst, err := st.Fleets["alpha"].GetInstance(name)
	if err != nil {
		t.Fatalf("instance %q not found: %v", name, err)
	}
	if !inst.Automated {
		t.Fatalf("scheduler-spawned instance should be marked Automated: %+v", inst)
	}
}

func TestDueSchedulesFiresOncePerMinute(t *testing.T) {
	// 2026-06-22 is a Monday at 09:00.
	now := time.Date(2026, 6, 22, 9, 0, 30, 0, time.UTC)
	fleets := scheduleFleet([]fleet.Trigger{
		{Name: "match", Type: fleet.TriggerSchedule, AgentNames: []string{"a"}, Cron: "0 9 * * 1"},
		{Name: "nomatch", Type: fleet.TriggerSchedule, AgentNames: []string{"a"}, Cron: "0 10 * * 1"},
		{Name: "webhook", Type: fleet.TriggerWebhook, AgentNames: []string{"a"}, WebhookName: "x"},
		{Name: "badcron", Type: fleet.TriggerSchedule, AgentNames: []string{"a"}, Cron: "not cron"},
	}, []fleet.Agent{{Name: "a"}})

	lastFired := map[string]time.Time{}
	due := dueCronTriggers(fleets, now, lastFired)
	if len(due) != 1 || due[0].trigger.Name != "match" {
		t.Fatalf("want only 'match' to fire, got %+v", due)
	}

	// Same minute again: no re-fire.
	if again := dueCronTriggers(fleets, now.Add(20*time.Second), lastFired); len(again) != 0 {
		t.Fatalf("trigger re-fired within the same minute: %+v", again)
	}

	// Next matching week: fires again.
	next := now.AddDate(0, 0, 7)
	if again := dueCronTriggers(fleets, next, lastFired); len(again) != 1 {
		t.Fatalf("trigger should fire on the next matching minute: %+v", again)
	}
}

func TestDueSchedulesSkipsDisabled(t *testing.T) {
	// 2026-06-22 09:00 is a Monday; both triggers match the minute, but the
	// disabled one must never fire.
	now := time.Date(2026, 6, 22, 9, 0, 30, 0, time.UTC)
	fleets := scheduleFleet([]fleet.Trigger{
		{Name: "on", Type: fleet.TriggerSchedule, AgentNames: []string{"a"}, Cron: "0 9 * * 1"},
		{Name: "off", Type: fleet.TriggerSchedule, AgentNames: []string{"a"}, Cron: "0 9 * * 1", Disabled: true},
	}, []fleet.Agent{{Name: "a"}})

	lastFired := map[string]time.Time{}
	due := dueCronTriggers(fleets, now, lastFired)
	if len(due) != 1 || due[0].trigger.Name != "on" {
		t.Fatalf("want only the enabled trigger to fire, got %+v", due)
	}
	// A disabled trigger should not even be recorded as fired, so re-enabling it
	// later fires on the next matching minute rather than being suppressed.
	if _, ok := lastFired["alpha\x00off"]; ok {
		t.Fatal("disabled trigger should not record a lastFired entry")
	}
}

func TestDueSchedulesPrunesStaleLastFired(t *testing.T) {
	now := time.Date(2026, 6, 22, 9, 0, 30, 0, time.UTC) // Monday 09:00
	fleets := scheduleFleet([]fleet.Trigger{
		{Name: "match", Type: fleet.TriggerSchedule, AgentNames: []string{"a"}, Cron: "0 9 * * 1"},
	}, []fleet.Agent{{Name: "a"}})

	lastFired := map[string]time.Time{}
	dueCronTriggers(fleets, now, lastFired)
	if _, ok := lastFired["alpha\x00match"]; !ok {
		t.Fatal("expected lastFired entry for the fired trigger")
	}
	// A stale entry (trigger that no longer exists) plus the live one.
	lastFired["alpha\x00deleted"] = now
	dueCronTriggers(fleets, now.Add(time.Minute), lastFired)
	if _, ok := lastFired["alpha\x00deleted"]; ok {
		t.Fatal("stale lastFired entry should have been pruned")
	}
	if _, ok := lastFired["alpha\x00match"]; !ok {
		t.Fatal("live trigger's lastFired entry must be kept")
	}
}

func TestAgentsForTrigger(t *testing.T) {
	f := &fleet.Fleet{Settings: fleet.FleetSettings{Agents: []fleet.Agent{{Name: "a"}, {Name: "b"}}}}
	got := agentsForTrigger(f, fleet.Trigger{AgentNames: []string{"b", "ghost", "a"}})
	if len(got) != 2 || got[0].Name != "b" || got[1].Name != "a" {
		t.Fatalf("agentsForTrigger = %+v", got)
	}
}

func TestAutomationInstanceName(t *testing.T) {
	now := time.Date(2026, 6, 22, 9, 0, 0, 0, time.UTC)
	n1 := automationInstanceName("My Builder!", now)
	n2 := automationInstanceName("My Builder!", now)
	if n1 == n2 {
		t.Fatalf("names should be unique: %q == %q", n1, n2)
	}
	for _, n := range []string{n1, n2} {
		if err := fleet.ValidateInstanceName(n); err != nil {
			t.Fatalf("invalid instance name %q: %v", n, err)
		}
		if !strings.HasPrefix(n, "my-builder-") {
			t.Fatalf("sanitized name unexpected: %q", n)
		}
	}
}

// A daemon started again counts its run names from 1 again: the name a
// record of the fleet holds (the last daemon's interrupted create, still
// being destroyed) is passed over, not created over ("already exists").
func TestFreeAutomationInstanceNameSkipsTheFleetsRecords(t *testing.T) {
	isolateFleetDir(t)
	orig := atomic.LoadInt64(&automationSeq)
	t.Cleanup(func() { atomic.StoreInt64(&automationSeq, orig) })
	now := time.Date(2026, 10, 12, 1, 56, 20, 0, time.UTC)
	if err := state.Save(&state.State{Fleets: map[string]*fleet.Fleet{
		"alpha": {Name: "alpha", Instances: []*fleet.Instance{{Name: "queuer-015620-1", Status: fleet.StatusDeleting}}},
	}}); err != nil {
		t.Fatal(err)
	}
	atomic.StoreInt64(&automationSeq, 0)
	if got := freeAutomationInstanceName("alpha", "queuer", now); got != "queuer-015620-2" {
		t.Fatalf("a run of a restarted daemon is named %q, want queuer-015620-2 past the record", got)
	}
	atomic.StoreInt64(&automationSeq, 0)
	if got := freeAutomationInstanceName("beta", "queuer", now); got != "queuer-015620-1" {
		t.Fatalf("a fleet with no records names its run %q", got)
	}
}

// stubAutomationSeams overrides the live operation seams for the duration of a
// test, returning a restore function and recorders.
type seamRecorder struct {
	launched []string
	reaped   []string
	activity func(now time.Time) (agentdetect.State, bool)
}

func stubAutomationSeams(t *testing.T) *seamRecorder {
	t.Helper()
	rec := &seamRecorder{activity: func(time.Time) (agentdetect.State, bool) { return agentdetect.StateWaiting, true }}

	origLaunch := launchAutomationCommand
	origActivity := automationActivity
	origReap := reapAutomationInstance
	launchAutomationCommand = func(_ context.Context, _ *service, w *watchedAgent, _ *fleet.Instance) {
		rec.launched = append(rec.launched, w.instance)
	}
	automationActivity = func(_ *service, _ *watchedAgent, _ *fleet.Instance, now time.Time) (agentdetect.State, bool) {
		return rec.activity(now)
	}
	reapAutomationInstance = func(_ *service, _, instanceName string) error {
		rec.reaped = append(rec.reaped, instanceName)
		return nil
	}
	t.Cleanup(func() {
		launchAutomationCommand = origLaunch
		automationActivity = origActivity
		reapAutomationInstance = origReap
	})
	return rec
}

func watchedState(status fleet.InstanceStatus) *state.State {
	return &state.State{Fleets: map[string]*fleet.Fleet{
		"alpha": {Name: "alpha", Instances: []*fleet.Instance{
			{Name: "agent-1", Status: status, ContainerID: "c1"},
		}},
	}}
}

func newWatchedScheduler(now time.Time) *scheduler {
	sched := newScheduler()
	sched.watched["alpha/agent-1"] = &watchedAgent{
		fleet: "alpha", instance: "agent-1",
		spawnedAt: now, lastActive: now,
	}
	return sched
}

func TestServiceWatchedLaunchesWhenRunning(t *testing.T) {
	rec := stubAutomationSeams(t)
	s := &service{}
	now := time.Date(2026, 6, 22, 9, 0, 0, 0, time.UTC)
	sched := newWatchedScheduler(now)

	// Still creating → no launch.
	s.serviceWatched(context.Background(), sched, watchedState(fleet.StatusCreating), now)
	if len(rec.launched) != 0 {
		t.Fatalf("should not launch before running: %v", rec.launched)
	}

	// Running → launch once, mark launched.
	s.serviceWatched(context.Background(), sched, watchedState(fleet.StatusRunning), now)
	if len(rec.launched) != 1 || rec.launched[0] != "agent-1" {
		t.Fatalf("expected one launch, got %v", rec.launched)
	}
	if !sched.watched["alpha/agent-1"].launched {
		t.Fatal("watched agent should be marked launched")
	}
}

func TestServiceWatchedReapsIdle(t *testing.T) {
	rec := stubAutomationSeams(t)
	s := &service{}
	t0 := time.Date(2026, 6, 22, 9, 0, 0, 0, time.UTC)
	sched := newWatchedScheduler(t0)
	sched.watched["alpha/agent-1"].launched = true
	st := watchedState(fleet.StatusRunning)

	// Working keeps it alive and resets the idle clock.
	rec.activity = func(time.Time) (agentdetect.State, bool) { return agentdetect.StateWorking, true }
	s.serviceWatched(context.Background(), sched, st, t0.Add(time.Minute))
	if len(rec.reaped) != 0 {
		t.Fatalf("working agent must not be reaped: %v", rec.reaped)
	}

	// Idle but within the timeout → not reaped.
	rec.activity = func(time.Time) (agentdetect.State, bool) { return agentdetect.StateWaiting, true }
	s.serviceWatched(context.Background(), sched, st, t0.Add(2*time.Minute))
	if len(rec.reaped) != 0 {
		t.Fatalf("agent reaped too early: %v", rec.reaped)
	}

	// Idle past the timeout (measured from the last Working at t0+1m) → reaped.
	s.serviceWatched(context.Background(), sched, st, t0.Add(time.Minute+automationIdleTimeout))
	if len(rec.reaped) != 1 || rec.reaped[0] != "agent-1" {
		t.Fatalf("expected reap, got %v", rec.reaped)
	}
	if _, still := sched.watched["alpha/agent-1"]; still {
		t.Fatal("reaped agent should be dropped from the watch set")
	}
}

// A launch script can wait for another install in the instance for longer than
// an idle agent is kept. Its instance is not idle until it returns.
func TestServiceWatchedKeepsAgentWhileLaunching(t *testing.T) {
	t0 := time.Date(2026, 6, 22, 9, 0, 0, 0, time.UTC)
	for _, returns := range []bool{true, false} {
		rec := stubAutomationSeams(t)
		rec.activity = func(time.Time) (agentdetect.State, bool) { return agentdetect.StateNotRunning, true }
		launchEnd := make(chan struct{})
		launchAutomationCommand = func(_ context.Context, _ *service, w *watchedAgent, _ *fleet.Instance) { w.launchEnd = launchEnd }
		s, sched, st := &service{}, newWatchedScheduler(t0), watchedState(fleet.StatusRunning)
		tick := func(at time.Duration) { s.serviceWatched(context.Background(), sched, st, t0.Add(at)) }

		tick(0)
		last := automationLaunchTimeout - time.Second
		for at := time.Minute; at < last; at += time.Minute {
			tick(at)
		}
		tick(last)
		if len(rec.reaped) != 0 {
			t.Fatal("reaped while its launch script runs")
		}
		if returns {
			close(launchEnd)
		}
		tick(last + automationIdleTimeout - time.Second)
		if len(rec.reaped) != 0 {
			t.Fatalf("returns=%v: reaped before it was idle for %s", returns, automationIdleTimeout)
		}
		tick(last + automationIdleTimeout)
		if len(rec.reaped) != 1 {
			t.Fatalf("returns=%v: an idle agent was not reaped", returns)
		}
	}
}

func TestSchedulerTickKeepsWatchAfterFiring(t *testing.T) {
	// Regression: schedulerTick used the pre-fire state snapshot for
	// serviceWatched, so the just-created instance wasn't visible and the watch
	// entry was deleted the same tick — the agent never launched.
	rec := stubAutomationSeams(t)
	// The firing writes its trigger's event log under ~/.fleet.
	isolateFleetDir(t)

	st := &state.State{Fleets: map[string]*fleet.Fleet{
		"alpha": {Name: "alpha", Remote: "file:///x", Settings: fleet.FleetSettings{
			Agents:   []fleet.Agent{{Name: "echoer", Backend: fleet.BackendDevcontainer}},
			Triggers: []fleet.Trigger{{Name: "t", Type: fleet.TriggerSchedule, AgentNames: []string{"echoer"}, Cron: "* * * * *", Prompt: "hi"}},
		}},
	}}

	origLoad := scheduleLoadState
	scheduleLoadState = func() (*state.State, error) { return st, nil }
	origCreate := createAutomationInstance
	// Mimic startCreateInstanceJob: synchronously add a StatusCreating record.
	createAutomationInstance = func(_ *service, fleetName string, _ fleet.Agent, _ time.Time) (string, error) {
		st.Fleets[fleetName].Instances = append(st.Fleets[fleetName].Instances,
			&fleet.Instance{Name: "echoer-inst", Status: fleet.StatusCreating, ContainerID: "c1"})
		return "echoer-inst", nil
	}
	t.Cleanup(func() { scheduleLoadState = origLoad; createAutomationInstance = origCreate })

	s := &service{}
	sched := newScheduler()
	now := time.Date(2026, 6, 22, 9, 0, 30, 0, time.UTC)

	// Tick 1: fires + creates the (Creating) instance. The watch entry must
	// survive — not be deleted by serviceWatched running on stale state.
	s.schedulerTick(context.Background(), sched, now)
	w, ok := sched.watched["alpha/echoer-inst"]
	if !ok {
		t.Fatal("watch entry must survive the firing tick")
	}
	if w.launched || len(rec.launched) != 0 {
		t.Fatal("agent must not launch while the instance is still Creating")
	}

	// Tick 2 (same minute → no re-fire): instance now Running → agent launches.
	st.Fleets["alpha"].Instances[0].Status = fleet.StatusRunning
	s.schedulerTick(context.Background(), sched, now.Add(10*time.Second))
	if len(rec.launched) != 1 || rec.launched[0] != "echoer-inst" {
		t.Fatalf("agent should launch once the instance is running, got %v", rec.launched)
	}
}

func TestBuildAgentLaunchScript(t *testing.T) {
	// The substituted command (prompt already inside it) must run via an
	// interactive bash so ~/.bashrc is sourced and the agent (e.g. ~/.local/bin/
	// claude) is found — a bare tmux `sh -c` does not source it and the session
	// dies instantly.
	cmd := fleet.SubstituteAgentCommand(fleet.DefaultAgentCommand, "do it", "be terse")
	script := buildAgentLaunchScript("inst~agent", cmd)
	for _, want := range []string{
		"tmux new-session -d -s 'inst~agent'",
		"bash -ic ",
		// Both prompts are carried by the command (single-quote-escaped); no
		// send-keys.
		"be terse",
		"do it",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("launch script missing %q\n%s", want, script)
		}
	}
	if strings.Contains(script, "send-keys") {
		t.Fatalf("launch should not use send-keys anymore:\n%s", script)
	}
}

func TestServiceWatchedConcurrentProbesReapAll(t *testing.T) {
	rec := stubAutomationSeams(t)
	rec.activity = func(time.Time) (agentdetect.State, bool) { return agentdetect.StateWaiting, true }
	s := &service{}
	t0 := time.Date(2026, 6, 22, 9, 0, 0, 0, time.UTC)

	// Several idle agents probed concurrently must all reap, with the watch set
	// fully drained (no double-count / drop under the fan-out).
	const n = 5
	sched := newScheduler()
	insts := make([]*fleet.Instance, 0, n)
	for i := 0; i < n; i++ {
		name := automationInstanceName("agent", t0.Add(time.Duration(i)*time.Second))
		insts = append(insts, &fleet.Instance{Name: name, Status: fleet.StatusRunning, ContainerID: "c"})
		sched.watched["alpha/"+name] = &watchedAgent{
			fleet: "alpha", instance: name, launched: true,
			spawnedAt: t0, lastActive: t0,
		}
	}
	st := &state.State{Fleets: map[string]*fleet.Fleet{"alpha": {Name: "alpha", Instances: insts}}}

	s.serviceWatched(context.Background(), sched, st, t0.Add(automationIdleTimeout))
	if len(rec.reaped) != n {
		t.Fatalf("expected %d reaps, got %d (%v)", n, len(rec.reaped), rec.reaped)
	}
	if len(sched.watched) != 0 {
		t.Fatalf("watch set should be drained, still has %d", len(sched.watched))
	}
}

// TestFireWebhookBatchSpawns exercises the webhook critical path on the scheduler
// goroutine: a delivered fire batch resolves the trigger's agents and registers
// each as a watched instance (the same lifecycle scheduled triggers use).
func TestFireWebhookBatchSpawns(t *testing.T) {
	// The firing writes its trigger's event log under ~/.fleet.
	isolateFleetDir(t)
	st := &state.State{Fleets: map[string]*fleet.Fleet{
		"alpha": {Name: "alpha", Settings: fleet.FleetSettings{
			Agents: []fleet.Agent{
				{Name: "a", Command: "cmdA", SystemPrompt: "sysA", Backend: fleet.BackendDevcontainer},
				{Name: "b", Command: "cmdB", Backend: fleet.BackendDevcontainer},
			},
		}},
	}}
	origLoad := scheduleLoadState
	scheduleLoadState = func() (*state.State, error) { return st, nil }
	origCreate := createAutomationInstance
	var created []string
	createAutomationInstance = func(_ *service, _ string, ag fleet.Agent, _ time.Time) (string, error) {
		name := "inst-" + ag.Name
		created = append(created, name)
		return name, nil
	}
	t.Cleanup(func() { scheduleLoadState = origLoad; createAutomationInstance = origCreate })

	s := &service{}
	sched := newScheduler()
	now := time.Date(2026, 6, 22, 9, 0, 0, 0, time.UTC)

	// One trigger activating both agents, with a prompt.
	trig := fleet.Trigger{Name: "ci", Type: fleet.TriggerWebhook, AgentNames: []string{"a", "b"}, WebhookName: "ci", Prompt: "go"}
	s.fireTriggerBatch(sched, []triggerFire{{fleet: "alpha", trigger: trig}}, now)

	if len(created) != 2 {
		t.Fatalf("expected 2 instances created, got %v", created)
	}
	wa := sched.watched["alpha/inst-a"]
	if wa == nil {
		t.Fatal("agent a was not registered in the watch set")
	}
	if wa.command != "cmdA" || wa.systemPrompt != "sysA" || wa.prompt != "go" {
		t.Fatalf("watched agent a carries the wrong fields: %+v", wa)
	}
	if sched.watched["alpha/inst-b"] == nil {
		t.Fatal("agent b was not registered in the watch set")
	}
}

// TestFireWebhookBatchSkipsMissingAgents confirms a fire whose trigger references
// an agent that no longer exists is skipped (no crash, no watch entry), per fleet.
func TestFireWebhookBatchSkipsMissingAgents(t *testing.T) {
	st := &state.State{Fleets: map[string]*fleet.Fleet{
		"alpha": {Name: "alpha", Settings: fleet.FleetSettings{Agents: nil}}, // no agents
	}}
	origLoad := scheduleLoadState
	scheduleLoadState = func() (*state.State, error) { return st, nil }
	origCreate := createAutomationInstance
	createAutomationInstance = func(*service, string, fleet.Agent, time.Time) (string, error) {
		t.Fatal("createAutomationInstance must not run when the trigger has no live agents")
		return "", nil
	}
	t.Cleanup(func() { scheduleLoadState = origLoad; createAutomationInstance = origCreate })

	s := &service{}
	sched := newScheduler()
	trig := fleet.Trigger{Name: "ci", Type: fleet.TriggerWebhook, AgentNames: []string{"gone"}, WebhookName: "ci"}
	s.fireTriggerBatch(sched, []triggerFire{{fleet: "alpha", trigger: trig}}, time.Now())
	if len(sched.watched) != 0 {
		t.Fatalf("no watch entries expected, got %d", len(sched.watched))
	}
}

// TestDueCronTriggersIncludesBash confirms the shared cron sampler returns BOTH
// schedule and bash triggers (they are the cron-driven types) and skips webhooks.
func TestDueCronTriggersIncludesBash(t *testing.T) {
	now := time.Date(2026, 6, 22, 9, 0, 30, 0, time.UTC) // Monday 09:00
	fleets := scheduleFleet([]fleet.Trigger{
		{Name: "sched", Type: fleet.TriggerSchedule, AgentNames: []string{"a"}, Cron: "0 9 * * 1"},
		{Name: "bash", Type: fleet.TriggerBash, AgentNames: []string{"a"}, Cron: "0 9 * * 1", Script: "true"},
		{Name: "wh", Type: fleet.TriggerWebhook, AgentNames: []string{"a"}, WebhookName: "x"},
	}, []fleet.Agent{{Name: "a"}})

	due := dueCronTriggers(fleets, now, map[string]time.Time{})
	names := map[string]bool{}
	for _, d := range due {
		names[d.trigger.Name] = true
	}
	if len(due) != 2 || !names["sched"] || !names["bash"] {
		t.Fatalf("expected schedule + bash to be due (webhook excluded), got %+v", due)
	}
}

// TestSchedulerTickBashProbe confirms a due bash trigger is probed (off the tick)
// rather than spawning an instance directly the way a schedule trigger does — and
// that a bash trigger whose agents no longer exist is NOT probed (the command has
// side effects, so it must not run just to discard the result).
func TestSchedulerTickBashProbe(t *testing.T) {
	stubAutomationSeams(t) // serviceWatched runs against an empty watch set

	st := &state.State{Fleets: map[string]*fleet.Fleet{
		"alpha": {Name: "alpha", Settings: fleet.FleetSettings{
			Agents: []fleet.Agent{{Name: "a", Backend: fleet.BackendDevcontainer}},
			Triggers: []fleet.Trigger{
				{Name: "poll", Type: fleet.TriggerBash, AgentNames: []string{"a"}, Cron: "* * * * *", Script: "true"},
				// References a deleted agent -> no live agents -> must be skipped.
				{Name: "orphan", Type: fleet.TriggerBash, AgentNames: []string{"ghost"}, Cron: "* * * * *", Script: "true"},
			},
		}},
	}}
	origLoad := scheduleLoadState
	scheduleLoadState = func() (*state.State, error) { return st, nil }
	origCreate := createAutomationInstance
	createAutomationInstance = func(*service, string, fleet.Agent, time.Time) (string, error) {
		t.Fatal("a bash trigger must not create an instance from the tick (only on a passing probe)")
		return "", nil
	}
	origProbe := startBashProbe
	var probed []string
	startBashProbe = func(_ *service, fleetName string, trigger fleet.Trigger) {
		probed = append(probed, fleetName+"/"+trigger.Name)
	}
	t.Cleanup(func() {
		scheduleLoadState = origLoad
		createAutomationInstance = origCreate
		startBashProbe = origProbe
	})

	s := &service{}
	sched := newScheduler()
	s.schedulerTick(context.Background(), sched, time.Date(2026, 6, 22, 9, 0, 30, 0, time.UTC))

	if len(probed) != 1 || probed[0] != "alpha/poll" {
		t.Fatalf("expected the bash trigger to be probed once, got %v", probed)
	}
	if len(sched.watched) != 0 {
		t.Fatalf("no watch entry should exist until the probe fires, got %d", len(sched.watched))
	}
}

// TestStartBashProbe drives the real probe: a zero exit hands a fire (carrying the
// command's stdout as the body) to the scheduler via triggerFires; a non-zero exit
// fires nothing.
func TestStartBashProbe(t *testing.T) {
	orig := runBashScript
	t.Cleanup(func() { runBashScript = orig })

	s := &service{bgCtx: context.Background(), triggerFires: make(chan []triggerFire, 1)}
	trig := fleet.Trigger{Name: "poll", Type: fleet.TriggerBash, AgentNames: []string{"a"}, Cron: "* * * * *", Script: "echo hi"}

	// Zero exit → fires, carrying stdout as the payload body.
	runBashScript = func(_ context.Context, script string) ([]byte, bool, error) {
		if script != "echo hi" {
			t.Errorf("probe ran the wrong script: %q", script)
		}
		return []byte("payload-out\n"), true, nil
	}
	startBashProbe(s, "alpha", trig)
	select {
	case batch := <-s.triggerFires:
		if len(batch) != 1 || batch[0].fleet != "alpha" || batch[0].trigger.Name != "poll" {
			t.Fatalf("unexpected fire batch: %+v", batch)
		}
		if string(batch[0].body) != "payload-out\n" {
			t.Fatalf("body = %q, want the command's stdout", batch[0].body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected a fire on a zero exit")
	}

	// Non-zero exit → nothing fires. A non-firing probe sends nothing on
	// triggerFires, so signal completion via `ran` to synchronize with the probe
	// goroutine (otherwise the deferred runBashScript restore races its read).
	ran := make(chan struct{}, 1)
	runBashScript = func(context.Context, string) ([]byte, bool, error) {
		defer func() { ran <- struct{}{} }()
		return []byte("ignored"), false, errors.New("exit status 1")
	}
	startBashProbe(s, "alpha", trig)
	<-ran // the probe ran its (non-zero) command; it will not fire
	select {
	case batch := <-s.triggerFires:
		t.Fatalf("a non-zero exit must not fire, got %+v", batch)
	default:
		// good: nothing queued
	}
}

// Once the scheduler stops taking fires, every batch is either the
// scheduler's or refused to its sender: closeFires returns the ones handed
// over (a sender still waiting on a full buffer too), and a later hand-over
// is refused.
func TestCloseFiresKeepsEveryBatchHandedOver(t *testing.T) {
	ctx := context.Background()
	batch := func(name string) []triggerFire {
		return []triggerFire{{fleet: "alpha", trigger: fleet.Trigger{Name: name}}}
	}

	s := &service{triggerFires: make(chan []triggerFire, 2)}
	for _, name := range []string{"a", "b"} {
		if !s.handFires(ctx, batch(name), time.Second) {
			t.Fatalf("batch %s was not taken into the buffer", name)
		}
	}
	if left := s.closeFires(); len(left) != 2 || left[0][0].trigger.Name != "a" || left[1][0].trigger.Name != "b" {
		t.Fatalf("closeFires = %+v, want batches a and b in order", left)
	}
	if s.handFires(ctx, batch("c"), 0) {
		t.Fatal("a batch was handed over after closeFires")
	}

	// A sender racing the close, on an unbuffered channel: it is told the
	// scheduler has its batch exactly when closeFires returns it.
	for i := range 200 {
		s := &service{triggerFires: make(chan []triggerFire)}
		took := make(chan bool, 1)
		go func() { took <- s.handFires(ctx, batch("racer"), 0) }()
		left := s.closeFires()
		if got := <-took; got != (len(left) == 1) {
			t.Fatalf("round %d: the sender was told %v, closeFires returned %d batches", i, got, len(left))
		}
	}
}

// TestRunBashScript exercises the real exec seam: stdout is captured as the
// payload IN ISOLATION from stderr, and a non-zero exit reports failure with the
// stderr tail folded into the error.
func TestRunBashScript(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	ctx := context.Background()

	out, ok, err := runBashScript(ctx, "printf payload; printf oops >&2; exit 0")
	if !ok || err != nil {
		t.Fatalf("zero exit: ok=%v err=%v", ok, err)
	}
	if string(out) != "payload" {
		t.Fatalf("stdout = %q, want %q (stderr must be excluded from the payload)", out, "payload")
	}

	out, ok, err = runBashScript(ctx, "echo nope >&2; exit 3")
	if ok || err == nil {
		t.Fatalf("non-zero exit: want failure, got ok=%v err=%v", ok, err)
	}
	if !strings.Contains(err.Error(), "nope") {
		t.Errorf("error should carry the stderr tail, got: %v", err)
	}
}

// TestRunBashScriptBackgroundedGrandchildTimesOut guards the WaitDelay fix: a
// command that backgrounds a long-lived process which inherits the stdout pipe
// must NOT block Run() for that process's whole lifetime, and must be reported as
// not-fired (CommandContext kills only the direct shell). Without WaitDelay this
// blocks for the full `sleep` and falsely reports a zero exit.
func TestRunBashScriptBackgroundedGrandchildTimesOut(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, ok, err := runBashScript(ctx, "sleep 30 & echo hi")
	elapsed := time.Since(start)

	// WaitDelay (3s) bounds how long Run lingers after the deadline; 30s would mean
	// the deadline was ignored entirely.
	if elapsed > 10*time.Second {
		t.Fatalf("probe blocked %v on a backgrounded grandchild — WaitDelay not bounding it", elapsed)
	}
	if ok || err == nil {
		t.Fatalf("a timed-out probe must be reported as not-fired, got ok=%v err=%v", ok, err)
	}
}

// TestCappedBuffer verifies a probe's output capture is bounded: writes past the
// limit are retained-as-truncated but still fully consumed (so the command's pipe
// keeps draining and never backpressures), guarding the daemon against an OOM from
// a runaway script's stdout.
func TestCappedBuffer(t *testing.T) {
	c := &cappedBuffer{limit: 5}
	// A write that straddles the limit keeps only the first `limit` bytes...
	if n, err := c.Write([]byte("abcdefg")); n != 7 || err != nil {
		t.Fatalf("Write reported n=%d err=%v, want full length consumed", n, err)
	}
	if got := string(c.Bytes()); got != "abcde" {
		t.Fatalf("retained %q, want %q", got, "abcde")
	}
	// ...and further writes past the cap are fully consumed but stored nowhere.
	if n, err := c.Write([]byte("hij")); n != 3 || err != nil {
		t.Fatalf("over-cap Write reported n=%d err=%v, want full length consumed", n, err)
	}
	if got := string(c.Bytes()); got != "abcde" || c.Len() != 5 {
		t.Fatalf("buffer grew past the cap: %q (len %d)", got, c.Len())
	}
}

// TestRunBashScriptCapsOutput drives the real exec seam to confirm a script that
// emits more than maxBashOutputSize bytes has its captured payload bounded (not
// the full firehose), while still exiting 0 / firing.
func TestRunBashScriptCapsOutput(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	// Emit ~2x the cap of zero bytes on stdout, fast.
	out, ok, err := runBashScript(context.Background(),
		"head -c "+strconv.Itoa(2*maxBashOutputSize)+" /dev/zero")
	if !ok || err != nil {
		t.Fatalf("script should exit 0: ok=%v err=%v", ok, err)
	}
	if len(out) != maxBashOutputSize {
		t.Fatalf("captured %d bytes, want it capped at %d", len(out), maxBashOutputSize)
	}

	// stderr feeds only the failure log, so it gets a much smaller cap — a verbose
	// stderr on a failing probe must not bloat the error/log line.
	_, ok, err = runBashScript(context.Background(),
		"yes x | head -c "+strconv.Itoa(2*maxBashStderrSize)+" >&2; exit 1")
	if ok || err == nil {
		t.Fatalf("non-zero exit: want failure, got ok=%v err=%v", ok, err)
	}
	if len(err.Error()) > maxBashStderrSize+256 { // +256 slack for the wrapping prefix
		t.Fatalf("error carries %d bytes of stderr, want it capped near %d", len(err.Error()), maxBashStderrSize)
	}
}

// TestProbeFailureIsAlarming pins the not-fired logging decision: a clean
// non-zero exit (condition not met) is silent, but a timeout must warn even though
// a SIGKILL'd timeout surfaces as an *exec.ExitError too — so the deadline, not the
// error type, is what distinguishes it.
func TestProbeFailureIsAlarming(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	exitErr := exec.Command("bash", "-c", "exit 1").Run() // a real *exec.ExitError
	if exitErr == nil {
		t.Fatal("expected a non-nil exit error from `exit 1`")
	}

	deadline, cancelD := context.WithDeadline(context.Background(), time.Unix(0, 0)) // already past
	defer cancelD()
	canceled, cancelC := context.WithCancel(context.Background())
	cancelC()

	cases := []struct {
		name string
		ctx  context.Context
		err  error
		want bool
	}{
		{"clean non-zero exit stays silent", context.Background(), exitErr, false},
		{"timeout warns (SIGKILL still surfaces as ExitError)", deadline, exitErr, true},
		{"non-exit failure warns", context.Background(), errors.New("exec: \"bash\": not found"), true},
		{"shutdown cancel stays silent", canceled, exitErr, false},
	}
	for _, c := range cases {
		if got := probeFailureIsAlarming(c.ctx, c.err); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestEnvDurationDefault(t *testing.T) {
	const name = "FLEET_TEST_DURATION_KNOB"
	def := 2 * time.Minute
	cases := []struct {
		val  string
		set  bool
		want time.Duration
	}{
		{set: false, want: def},             // unset → default
		{val: "", set: true, want: def},     // blank → default
		{val: "  ", set: true, want: def},   // whitespace → default
		{val: "nope", set: true, want: def}, // unparseable → default
		{val: "0s", set: true, want: def},   // non-positive → default
		{val: "-5s", set: true, want: def},  // negative → default
		{val: "20s", set: true, want: 20 * time.Second},
		{val: "1m30s", set: true, want: 90 * time.Second},
	}
	for _, c := range cases {
		if c.set {
			t.Setenv(name, c.val)
		} else {
			os.Unsetenv(name)
		}
		if got := envDurationDefault(name, def); got != c.want {
			t.Fatalf("envDurationDefault(%q set=%v) = %v, want %v", c.val, c.set, got, c.want)
		}
	}
}

func TestServiceWatchedDropsGoneInstance(t *testing.T) {
	stubAutomationSeams(t)
	s := &service{}
	now := time.Date(2026, 6, 22, 9, 0, 0, 0, time.UTC)
	sched := newWatchedScheduler(now)

	// Instance not present in state (destroyed) → dropped from the watch set.
	s.serviceWatched(context.Background(), sched, &state.State{Fleets: map[string]*fleet.Fleet{"alpha": {Name: "alpha"}}}, now)
	if _, still := sched.watched["alpha/agent-1"]; still {
		t.Fatal("vanished instance should be dropped from the watch set")
	}
}

// A cluster run still creating past automationCreateTimeout is destroyed and
// dropped, and its firing's trigger log says why; a run on another backend
// keeps waiting, as before, and so does a cluster run inside the deadline.
func TestServiceWatchedDestroysAnOverdueClusterCreate(t *testing.T) {
	isolateFleetDir(t)
	rec := stubAutomationSeams(t)
	s := &service{}
	t0 := time.Date(2026, 10, 11, 9, 0, 0, 0, time.UTC)
	ev := &triggerEvent{kind: fleet.TriggerWebhook, triggerName: "hook", firedAt: t0, webhookName: "gh", body: []byte(`{"a":1}`)}
	logName := logTriggerEvent("alpha", ev)
	if logName == "" {
		t.Fatal("the trigger log was not written")
	}
	sched := newScheduler()
	for _, name := range []string{"k8s-1", "docker-1"} {
		sched.watched["alpha/"+name] = &watchedAgent{fleet: "alpha", instance: name, agent: "builder", spawnedAt: t0, lastActive: t0, event: ev, eventLog: logName}
	}
	st := &state.State{Fleets: map[string]*fleet.Fleet{"alpha": {Name: "alpha", Instances: []*fleet.Instance{
		{Name: "k8s-1", Status: fleet.StatusCreating, Backend: fleet.BackendKubernetes, KubeCluster: "minikube-abc234"},
		{Name: "docker-1", Status: fleet.StatusCreating, Backend: fleet.BackendDevcontainer},
	}}}}

	s.serviceWatched(context.Background(), sched, st, t0.Add(automationCreateTimeout-time.Second))
	if len(rec.reaped) != 0 || len(sched.watched) != 2 {
		t.Fatalf("reaped %v inside the deadline", rec.reaped)
	}
	s.serviceWatched(context.Background(), sched, st, t0.Add(automationCreateTimeout))
	if len(rec.reaped) != 1 || rec.reaped[0] != "k8s-1" {
		t.Fatalf("reaped %v past the deadline, want only the cluster run", rec.reaped)
	}
	if _, ok := sched.watched["alpha/k8s-1"]; ok {
		t.Fatal("the destroyed run is still watched")
	}
	if _, ok := sched.watched["alpha/docker-1"]; !ok {
		t.Fatal("the docker run lost its watch")
	}

	logs, _, err := readTriggerLogs("alpha", "hook")
	if err != nil {
		t.Fatal(err)
	}
	want := "# outcome: 2026-10-11T09:20:00Z builder: create of k8s-1 did not finish within 20m0s (FLEET_AUTOMATION_CREATE_TIMEOUT); it is being destroyed"
	if !strings.Contains(logs, want) {
		t.Fatalf("trigger log lacks the outcome %q:\n%s", want, logs)
	}
	// The payload still reads back for a run a restart has yet to launch.
	body, err := readTriggerEventBody("alpha", ev, logName, len(ev.body))
	if err != nil || string(body) != `{"a":1}` {
		t.Fatalf("payload after the outcome = %q, %v", body, err)
	}
}

// An outcome goes only to a firing's own log: an adopted run has none, and
// a log name that is not a plain event log is ignored.
func TestRecordTriggerOutcomeNeedsTheFiringsLog(t *testing.T) {
	isolateFleetDir(t)
	var wrote []string
	orig := appendTriggerOutcome
	appendTriggerOutcome = func(_, _, name string, _ time.Time, _, msg string) { wrote = append(wrote, name+": "+msg) }
	t.Cleanup(func() { appendTriggerOutcome = orig })
	now := time.Now()
	recordTriggerOutcome(&watchedAgent{fleet: "alpha", instance: "adopted-1", adopted: true}, now, "x")
	if len(wrote) != 0 {
		t.Fatalf("an adopted run wrote %v", wrote)
	}
	appendTriggerOutcome = orig
	orig("alpha", "hook", "../escape.log", now, "a", "x")
	if _, err := os.Stat(filepath.Join(state.TriggerLogsDir("alpha", "hook"), "..", "escape.log")); err == nil {
		t.Fatal("an outcome escaped the trigger's log directory")
	}
}
