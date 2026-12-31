package appview

import (
	"context"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

func TestConsole(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var wg sync.WaitGroup
		a := socketContainer("a", "api", "10.0.0.2", time.Now())
		starts, stops := 0, 0
		a.Target.Logs = func(ctx context.Context, tail uint32, follow bool, emit func(*fleetgrpc.AppLogLine)) error {
			if !follow || (starts == 0) != (tail == 0) {
				t.Errorf("start %d: tail %d follow %v", starts, tail, follow)
			}
			starts++
			emit(&fleetgrpc.AppLogLine{Previous: true, Text: "old"})
			for range 256 {
				emit(&fleetgrpc.AppLogLine{Text: "new"})
			}
			<-ctx.Done()
			stops++
			return ctx.Err()
		}
		c := newConsole()
		c.follow(t.Context(), &wg, []container{a})
		synctest.Wait()
		c.follow(t.Context(), &wg, []container{a})
		synctest.Wait()
		if starts != 1 || stops != 0 {
			t.Fatalf("started %d stopped %d", starts, stops)
		}
		b := c.batch(<-c.lines)
		if len(b.Logs.Lines) != 64 || b.Logs.Dropped == 0 || b.ID != 0 {
			t.Fatal("failed to bound the queue or report loss")
		}
		for _, line := range b.Logs.Lines {
			if line.Node != a.nodeID() || line.Text != "new" {
				t.Fatal(line)
			}
		}
		time.Sleep(time.Second)
		a.Started = time.Now()
		c.follow(t.Context(), &wg, []container{a})
		synctest.Wait()
		c.follow(t.Context(), &wg, nil)
		wg.Wait()
		if starts != 2 || stops != 2 {
			t.Fatalf("started %d stopped %d", starts, stops)
		}
	})
}

func TestConsoleLine(t *testing.T) {
	id := strings.Repeat("a", 32)
	line := &fleetgrpc.AppLogLine{Node: "api", Level: "warn", Time: 10, Text: "traceId=" + id + " token=SECRET", TraceId: "SECRET"}
	got := ConsoleLine(line)
	if got.TraceId != id || strings.Contains(got.Text, "SECRET") {
		t.Fatal(got)
	}
	line.Text = "SELECT name FROM users WHERE id='SECRET'"
	if ConsoleLine(line).Text != hidden {
		t.Fatal("unmasked query")
	}
	line.Level = "SECRET"
	if ConsoleLine(line) != nil {
		t.Fatal("unchecked level")
	}
}

func TestConsoleFailureWithoutOutput(t *testing.T) {
	var wg sync.WaitGroup
	a := socketContainer("a", "api", "10.0.0.2", time.Now())
	a.Target.Logs = func(context.Context, uint32, bool, func(*fleetgrpc.AppLogLine)) error {
		return context.DeadlineExceeded
	}
	c := newConsole()
	c.follow(t.Context(), &wg, []container{a})
	wg.Wait()
	select {
	case first := <-c.lines:
		if b := c.batch(first); b.Logs.Dropped != 1 || len(b.Logs.Lines) != 0 {
			t.Fatal("expected one missed stream and no fabricated line", b)
		}
	default:
		t.Fatal("a failed stream stays invisible until another container logs")
	}
}

func TestConsoleCrashBeforeDiscovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var wg sync.WaitGroup
		c := newConsole()
		a := socketContainer("a", "printer", "10.0.0.2", time.Now().Add(-time.Minute))
		a.Node.Status = "failing"
		reads := 0
		a.Target.Logs = func(ctx context.Context, tail uint32, follow bool, emit func(*fleetgrpc.AppLogLine)) error {
			reads++
			if follow || tail == 0 || tail > 256 {
				t.Errorf("wanted a bounded read of the failed run, got tail %d follow %v", tail, follow)
			}
			output := a.Started.Add(-time.Second).Format(time.RFC3339Nano) + " before collection\n" +
				a.Started.Format(time.RFC3339Nano) + " FATAL missing template token=qa-secret\n"
			return readLogStream(ctx, strings.NewReader(output), logSource{started: a.Started}, emit)
		}
		c.follow(t.Context(), &wg, []container{a})
		wg.Wait()
		if reads != 0 {
			t.Fatal("read a run that failed before collection")
		}
		// Two short-lived runs exit before the next discovery each time.
		for want := 1; want <= 2; want++ {
			time.Sleep(time.Second)
			a.Started = time.Now()
			for range 2 {
				c.follow(t.Context(), &wg, []container{a})
				wg.Wait()
			}
			if reads != want || len(c.lines) != 1 {
				t.Fatalf("run %d: read %d times, got %d new lines", want, reads, len(c.lines))
			}
			if line := <-c.lines; line == nil || line.Node != a.nodeID() || line.Level != "error" || line.Text != "FATAL missing template token="+hidden {
				t.Fatal(line)
			}
		}
	})
}

func TestConsoleStartupTailLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var wg sync.WaitGroup
		c := newConsole()
		c.follow(t.Context(), &wg, nil)
		time.Sleep(time.Second)
		a := socketContainer("a", "printer", "10.0.0.2", time.Now())
		time.Sleep(time.Second)
		a.Target.Logs = func(_ context.Context, tail uint32, _ bool, emit func(*fleetgrpc.AppLogLine)) error {
			for range tail {
				emit(&fleetgrpc.AppLogLine{Time: a.Started.UnixMilli(), Text: "startup"})
			}
			return nil
		}
		c.follow(t.Context(), &wg, []container{a})
		wg.Wait()
		if c.dropped.Load() == 0 {
			t.Fatal("a full startup tail could have omitted lines without a warning")
		}
	})
}
