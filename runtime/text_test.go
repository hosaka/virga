package runtime_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/runtime"
)

// bySection is a plan of two nodes, a summary and a postcondition, whose steps w carries out.
func bySection(w *world) func(p *plan.Plan, _ *model.Cluster) {
	return func(p *plan.Plan, _ *model.Cluster) {
		p.Gate("g1", holds)
		p.Gate("g2", holds)
		p.Summary("joins 2 nodes")
		p.Caution("wipes node-2:data")
		p.Section("node-1")
		p.Step(plan.Step{Name: "join node-1", Do: w.set("a"), Done: is("a")})
		p.Section("node-2")
		p.Note("node-2 stops 2 apps", "default/web", "default/db")
		p.Step(plan.Step{Name: "join node-2", Do: w.set("b"), Done: is("b")})
		p.Wait(plan.Wait{Name: "node-2 is online", Check: is("b"), Deadline: time.Minute})
		p.Post("p", is("b"))
	}
}

// operateWith carries out build's plan on w through target in a run of o, and returns the run.
func operateWith(t *testing.T, o runtime.Options, target *module.Target, w *world, q runtime.Request, build func(p *plan.Plan, c *model.Cluster)) (*runtime.Run, error) {
	t.Helper()

	o.Target, o.Modules = target, []module.Module{worldModule{w: w}}
	r, _ := start(t, o)
	runtime.SetInterval(t, 10*time.Millisecond)

	q.Name, q.Intent = "test.op", intent(build)

	return r, r.Operate(t.Context(), q)
}

// loggedBy is the log of r without the lines' times.
func loggedBy(t *testing.T, r *runtime.Run) []string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(r.Dir, "log"))
	if err != nil {
		t.Fatal(err)
	}

	var logged []string

	for line := range strings.Lines(string(data)) {
		_, text, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		logged = append(logged, text)
	}

	return logged
}

func TestPlanBySection(t *testing.T) {
	w := newWorld("a")

	out, _, err := operate(t, lab(), w, runtime.Request{DryRun: true}, bySection(w))

	want := []string{
		"2 gates ok",
		"plan test.op on lab: 0 nodes",
		"  joins 2 nodes",
		"  caution: wipes node-2:data",
		"  1 step to do, 1 done already",
		"",
		"[1/3] node-1",
		"  step join node-1: done already",
		"",
		"[2/3] node-2",
		"  note node-2 stops 2 apps:",
		"      default/web, default/db",
		"  step join node-2: to do",
		"  wait node-2 is online: to do",
		"",
		"[3/3] postconditions",
		"  post p: to check",
	}

	if err != nil || !slices.Equal(lines(out), want) {
		t.Fatalf("Operate() = %v with the output\n%s\nwant\n%s", err, out, strings.Join(want, "\n"))
	}
}

func TestRunBySection(t *testing.T) {
	w := newWorld("a")

	out, r, err := operate(t, lab(), w, runtime.Request{}, bySection(w))

	want := []string{
		"2 gates ok",
		"",
		"[1/3] node-1",
		"  step join node-1: done already",
		"",
		"[2/3] node-2",
		"  note node-2 stops 2 apps:",
		"      default/web, default/db",
		"  step join node-2: done",
		"  wait node-2 is online: done",
		"",
		"[3/3] postconditions",
		"  wait postconditions: done",
		"  post p: ok",
		"",
		done(r),
	}

	if err != nil || !slices.Equal(lines(out), want) {
		t.Fatalf("Operate() = %v with the output\n%s\nwant\n%s", err, out, strings.Join(want, "\n"))
	}

	wantLog := []string{
		"gate g1: ok", "gate g2: ok", "step join node-1: done already", "note node-2 stops 2 apps: default/web, default/db",
		"step join node-2: done", "wait node-2 is online: done", "wait postconditions: done", "post p: ok", done(r),
	}

	if !slices.Equal(loggedBy(t, r), wantLog) {
		t.Errorf("the log is %q, want a plain line per event, %q", loggedBy(t, r), wantLog)
	}

	log, err := r.Records().Log(r.ID)

	var sections []string
	for _, o := range log {
		sections = append(sections, fmt.Sprintf("%s %s in %q", o.Kind, o.Name, o.Section))
	}

	for _, want := range []string{`gate g1 in ""`, `step join node-2 in "node-2"`, `wait node-2 is online in "node-2"`, `post p in "postconditions"`} {
		if err != nil || !slices.Contains(sections, want) {
			t.Errorf("the record's log is %q, %v, want %s", sections, err, want)
		}
	}
}

func TestSummaryAboveTheQuestion(t *testing.T) {
	remote, _, _ := home(t)

	block := []string{"  joins 2 nodes", "  caution: wipes node-2:data", "  2 steps to do"}

	t.Run("asked", func(t *testing.T) {
		var out strings.Builder

		w, shown := newWorld(), ""
		q := runtime.Request{Confirm: func(string) (bool, error) {
			shown = out.String()

			return false, nil
		}}

		_, _ = operateWith(t, runtime.Options{Out: &out}, remote(), w, q, bySection(w))

		got := strings.Split(strings.TrimSuffix(shown, "\n"), "\n")
		if len(got) < 5 || got[len(got)-5] != "" || !strings.HasPrefix(got[len(got)-4], "plan test.op on home: ") || !slices.Equal(got[len(got)-3:], block) {
			t.Fatalf("above the question is\n%s\nwant an empty line, the header and %q last", shown, block)
		}

		if strings.Count(shown, "joins 2 nodes") != 2 {
			t.Errorf("the summary is there %d times, want it first and above the question", strings.Count(shown, "joins 2 nodes"))
		}
	})

	for name, tc := range map[string]struct {
		json bool
		q    runtime.Request
	}{
		"with --yes": {false, runtime.Request{Yes: true}},
		"in JSON":    {true, runtime.Request{Confirm: func(string) (bool, error) { return true, nil }}},
	} {
		t.Run(name, func(t *testing.T) {
			var out strings.Builder

			w := newWorld()

			_, err := operateWith(t, runtime.Options{Out: &out, JSON: tc.json}, remote(), w, tc.q, bySection(w))
			if err != nil || strings.Count(out.String(), "joins 2 nodes") != 1 {
				t.Fatalf("Operate() = %v with the output\n%s\nwant the summary once", err, out.String())
			}
		})
	}
}

func TestAListedRunSaysWhereItStarts(t *testing.T) {
	remote, _, _ := home(t)
	w := newWorld()

	out, r, err := operate(t, remote(), w, runtime.Request{Yes: true}, bySection(w))

	got := lines(out)
	started := slices.Index(got, "operation "+r.ID+": started")

	if err != nil || started < 0 || slices.Index(got, "  step join node-1: to do") > started || slices.Index(got, "  step join node-1: done") < started {
		t.Fatalf("Operate() = %v with the output\n%s\nwant operation %s: started between the plan and the run", err, out, r.ID)
	}
}

func TestGatesFold(t *testing.T) {
	runtime.SetInterval(t, time.Millisecond)

	w := newWorld()
	w.during = from(3, func() error {
		w.put("late")

		return nil
	})

	out, r, err := operate(t, lab(), w, runtime.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Gate("g1", holds)
		p.GateWithin("g2", time.Minute, is("late"))
		p.Gate("g3", holds)
	})

	want := []string{"gate g2: waiting, the world lacks late", "2 of 3 gates ok", "gate g2: ok", done(r)}
	if err != nil || !slices.Equal(lines(out), want) {
		t.Fatalf("Operate() = %v with the output %q, want %q", err, lines(out), want)
	}

	for _, gate := range []string{"gate g1: ok", "gate g2: ok", "gate g3: ok"} {
		if !slices.Contains(loggedBy(t, r), gate) {
			t.Errorf("the log is %q, want %s in it", loggedBy(t, r), gate)
		}
	}
}

func TestNoteItemsWrap(t *testing.T) {
	var items []string
	for i := range 22 {
		items = append(items, fmt.Sprintf("default/instance-%02d", i))
	}

	out, r, err := operate(t, lab(), newWorld(), runtime.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Note("node-2 stops 22 instances", items...)
	})
	if err != nil {
		t.Fatal(err)
	}

	got := lines(out)
	if len(got) != 8 || got[0] != "note node-2 stops 22 instances:" {
		t.Fatalf("the output is\n%s\nwant the note, its items on six lines and the end", out)
	}

	var shown []string

	for _, line := range got[1:7] {
		if len(line) > 100 || !strings.HasPrefix(line, "    default/") {
			t.Errorf("the line %q is %d long, want it indented and within 100", line, len(line))
		}

		shown = append(shown, strings.TrimSpace(line))
	}

	if strings.Join(shown, " ") != strings.Join(items, ", ") {
		t.Errorf("the items are %q, want each once, in order", shown)
	}

	if !slices.Contains(loggedBy(t, r), "note node-2 stops 22 instances: "+strings.Join(items, ", ")) {
		t.Errorf("the log is %q, want the note on one line", loggedBy(t, r))
	}
}

func TestColor(t *testing.T) {
	for name, tc := range map[string]struct {
		o       runtime.Options
		escapes bool
	}{
		"on a terminal":      {runtime.Options{Color: true}, true},
		"elsewhere":          {runtime.Options{}, false},
		"JSON on a terminal": {runtime.Options{Color: true, JSON: true}, false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld()

			var out strings.Builder

			tc.o.Out = &out

			r, err := operateWith(t, tc.o, lab(), w, runtime.Request{}, bySection(w))
			if err != nil {
				t.Fatal(err)
			}

			if strings.Contains(out.String(), "\x1b[") != tc.escapes {
				t.Errorf("the output has escape codes %t, want %t:\n%q", !tc.escapes, tc.escapes, out.String())
			}

			if strings.Contains(strings.Join(loggedBy(t, r), "\n"), "\x1b[") {
				t.Errorf("the log has escape codes: %q", loggedBy(t, r))
			}

			if !tc.o.JSON {
				return
			}

			for line := range strings.Lines(out.String()) {
				var e runtime.Event

				err := json.Unmarshal([]byte(line), &e)
				if err != nil || e.Kind == "" {
					t.Errorf("the line %q isn't an event: %v", line, err)
				}
			}
		})
	}
}

func TestSlowStep(t *testing.T) {
	runtime.SetSlow(t, 20*time.Millisecond)

	w := newWorld()

	out, _, err := operate(t, lab(), w, runtime.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "quick", Do: w.set("a")})
		p.Step(plan.Step{Name: "slow", Do: func(context.Context, *plan.Action) error {
			time.Sleep(60 * time.Millisecond)

			return nil
		}})
	})

	got := lines(out)
	if err != nil || len(got) != 4 || got[0] != "step quick: done" || got[1] != "step slow: running" || !strings.HasPrefix(got[2], "step slow: done, ") || !strings.HasSuffix(got[2], "ms") {
		t.Fatalf("Operate() = %v with the output %q, want the slow step running and how long it took", err, got)
	}
}
