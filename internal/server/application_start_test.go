package server

import (
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
)

func (a *testApplication) changeFleet(t *testing.T, change func(*fleet.Fleet)) {
	t.Helper()
	st, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	change(st.Fleets["alpha"])
	if err := state.Save(st); err != nil {
		t.Fatal(err)
	}
	a.applications.onState(st)
	synctest.Wait()
}

func TestApplicationAutoStartTelemetry(t *testing.T) {
	appTest(t, func(t *testing.T, a *testApplication) {
		a.restartHub(t)
		on := func(f *fleet.Fleet) { f.Settings.AutoStartTelemetry = true }
		off := func(f *fleet.Fleet) { f.Settings.AutoStartTelemetry = false }
		a.changeFleet(t, on)
		p := <-a.opens
		if !p.hello(t).Config.Collect {
			t.Fatal("enabling the fleet setting did not start the running instance")
		}
		p.send(t, appSnapshot("own"))
		p.send(t, appview.Event{Logs: &fleetgrpc.ApplicationLogsReply{Lines: []*fleetgrpc.AppLogLine{
			{Time: 123, Level: "info", Node: "n", Text: "before opening Application"},
		}}})
		a.changeFleet(t, off)
		time.Sleep(applicationStartInterval)
		if p.next(t, "contexts").Collect {
			t.Fatal("continued automatic collection with the setting off")
		}
		time.Sleep(a.applications.linger + time.Second)
		synctest.Wait()
		if r := a.query(t); len(r.Lines) != 1 || !strings.Contains(r.Sources.TelemetryDetail, "Auto-start") {
			t.Fatal("lost history or the reason for pausing", r)
		}
		a.restartHub(t)
		if len(a.opens) != 0 {
			t.Fatal("fleet default created a first-open preference")
		}

		a.changeFleet(t, on)
		<-a.opens
		a.restartHub(t)
		p = <-a.opens
		if !p.hello(t).Config.Collect {
			t.Fatal("daemon restart did not restore the fleet default")
		}
		p.send(t, appSnapshot("own"))
		a.collect(t, false)
		if p.next(t, "contexts").Collect {
			t.Fatal("explicit off was ignored")
		}
		a.restartHub(t)
		a.changeFleet(t, func(f *fleet.Fleet) { f.Instances[0].Status = fleet.StatusStopped })
		a.changeFleet(t, func(f *fleet.Fleet) {
			f.Instances[0].Status = fleet.StatusRunning
			f.Instances[0].ContainerID = "new"
		})
		if len(a.opens) > 0 || a.query(t).Sources.Telemetry != "off" {
			t.Fatal("overrode explicit off on stop, restart or rebuild")
		}
		// A different instance can reuse the name without inheriting off.
		a.changeFleet(t, func(f *fleet.Fleet) {
			f.Instances[0].CreatedAt = time.Now()
			f.Instances[0].ContainerID = "c1"
		})
		p = <-a.opens
		if !p.hello(t).Config.Collect {
			t.Fatal("did not start a newly created instance")
		}
		p.send(t, appSnapshot("own"))
		frames, leave := a.watch(t)
		<-frames
		leave()
		a.changeFleet(t, off)
		time.Sleep(a.applications.linger + time.Second)
		synctest.Wait()
		if len(a.applications.watches) != 1 || len(a.opens) != 0 || a.query(t).Sources.Telemetry == "off" {
			t.Fatal("changing the fleet default interrupted a panel's collection")
		}
		a.restartHub(t)
		if !(<-a.opens).hello(t).Config.Collect {
			t.Fatal("the panel open was not remembered")
		}
	})
}

func TestApplicationStaggersBackgroundStarts(t *testing.T) {
	appTest(t, func(t *testing.T, a *testApplication) {
		a.changeFleet(t, func(f *fleet.Fleet) {
			f.Settings.AutoStartTelemetry = true
			for i := 2; i <= 11; i++ {
				inst := *f.Instances[0]
				inst.Name = fmt.Sprint("i", i)
				inst.ContainerID = fmt.Sprint("c", i)
				if i == 11 {
					inst.Status = fleet.StatusStopped
				}
				f.Instances = append(f.Instances, &inst)
			}
		})
		a.restartHub(t)
		seen := map[string]bool{}
		for i := range 10 {
			if n := len(a.opens); n != 1 {
				t.Fatalf("start %d: got %d concurrent execs", i, n)
			}
			p := <-a.opens
			p.send(t, appview.Event{Ready: appview.Protocol, Build: appview.HelperBuild()})
			cfg := p.next(t, "open").Config
			if seen[cfg.ContainerID] || !cfg.Collect || cfg.ContainerID == "c11" {
				t.Fatal("duplicate, stopped or idle helper", cfg)
			}
			seen[cfg.ContainerID] = true
			a.changeFleet(t, func(f *fleet.Fleet) { f.Instances[0].Tag += "x" })
			time.Sleep(applicationStartInterval - time.Millisecond)
			synctest.Wait()
			if len(a.opens) != 0 {
				t.Fatal("a state update bypassed the stagger")
			}
			time.Sleep(time.Millisecond)
			synctest.Wait()
		}
		if len(a.opens) != 0 || len(a.applications.watches) != 10 {
			t.Fatalf("unexpected watches: %d", len(a.applications.watches))
		}
		// Cancel both the active start and every pending start.
		a.restartHub(t)
		<-a.opens
		a.changeFleet(t, func(f *fleet.Fleet) { f.Settings.AutoStartTelemetry = false })
		time.Sleep(a.applications.linger + 2*time.Second)
		synctest.Wait()
		if len(a.opens) != 0 || len(a.applications.watches) != 0 {
			t.Fatal("launched a cancelled start")
		}
	})
}

func TestApplicationDiscoveryWithoutPanel(t *testing.T) {
	appTest(t, func(t *testing.T, a *testApplication) {
		key := applicationKey{"alpha", "i1"}
		inst, err := resolveServerInstance(key.fleet, key.instance)
		if err != nil {
			t.Fatal(err)
		}
		v, err := a.applications.join(a.bgCtx, key, inst, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		defer v.leave()
		p := <-a.opens
		if p.hello(t).Config.Collect {
			t.Fatal("map lookup started telemetry")
		}
		p.send(t, appSnapshot("own"))
		if pref, err := preference(key, inst); err != nil || pref != nil {
			t.Fatal("map lookup created a panel preference", pref, err)
		}
		frames, leave := a.watch(t)
		defer leave()
		if f := <-frames; f.Sources.Telemetry == "off" || !p.next(t, "contexts").Collect || len(a.opens) != 0 {
			t.Fatal("first panel open did not start collection on the shared helper", f)
		}
	})
}
