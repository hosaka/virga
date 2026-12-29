package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
)

// writeRecord writes rec under state as an operation would, with an empty model and log, and is its directory.
func writeRecord(t *testing.T, state string, rec engine.Record) string {
	t.Helper()

	dir := filepath.Join(state, "operations", rec.ID)

	err := os.MkdirAll(dir, 0o700)
	if err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	files := map[string]string{"record.json": string(data), "model.json": `{"core":{"nodes":{},"members":{}},"world":{}}`, "log.jsonl": ""}
	for name, content := range files {
		err = os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600)
		if err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
	}

	return dir
}

// editRecord changes the record in dir as edit says.
func editRecord(t *testing.T, dir string, edit func(rec *engine.Record)) {
	t.Helper()

	path := filepath.Join(dir, "record.json")

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}

	var rec engine.Record

	err = json.Unmarshal(data, &rec)
	if err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}

	edit(&rec)

	data, err = json.Marshal(rec)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	err = os.WriteFile(path, data, 0o600)
	if err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
}

// outcomes are the log's lines as <kind> <name>: <outcome>.
func outcomes(log []engine.Outcome) []string {
	var texts []string
	for _, o := range log {
		text := fmt.Sprintf("%s %s: %s", o.Kind, o.Name, o.Outcome)
		if o.Unsent {
			text += ", unsent"
		}

		texts = append(texts, text)
	}

	return texts
}

func TestHolderOfIsStable(t *testing.T) {
	a, err := engine.HolderOf(os.Getpid())
	if err != nil {
		t.Fatalf("HolderOf() = %v, want nil", err)
	}

	b, err := engine.HolderOf(os.Getpid())
	if err != nil || a != b || a.Boot == "" || a.Start == 0 {
		t.Fatalf("HolderOf() = %+v, then %+v, %v, want the same twice, with a boot and a start", a, b, err)
	}
}

func TestRecordIsWritten(t *testing.T) {
	state := t.TempDir()
	w := newWorld("z")
	target := lab()
	target.ID = "env:lab:1"

	var running []engine.Record

	out, r, err := operateIn(t, state, target, w, engine.Request{Intent: intent(func(p *plan.Plan, _ *model.Cluster) {
		p.Gate("g1", holds)
		p.Gate("g2", holds)
		p.Step(plan.Step{Name: "a", Do: w.set("a"), Done: is("a")})
		p.Wait(plan.Wait{Name: "w", Check: is("a"), Deadline: time.Minute})
		p.Step(plan.Step{Name: "b", Do: func(ctx context.Context, a *plan.Action) error {
			running, _ = engine.OpenRecords(state).List()

			return w.set("b")(ctx, a)
		}})
		p.Post("p", is("b"))
	})})
	if err != nil {
		t.Fatalf("Operate() = %v, want nil", err)
	}

	holder, err := engine.HolderOf(os.Getpid())
	if err != nil || len(running) != 1 || running[0].Holder != holder {
		t.Fatalf("while it ran the records were %+v, want one held by this process, %+v, %v", running, holder, err)
	}

	records, err := r.Records().List()
	if err != nil || len(records) != 1 {
		t.Fatalf("List() = %+v, %v, want one record", records, err)
	}

	rec := records[0]
	if rec.ID != r.ID || rec.Operation != "test.op" || rec.Cluster != "env:lab:1" || rec.Target != "lab" || !rec.Virtual ||
		rec.Status != engine.Done || rec.Failure != "" || rec.Ended.IsZero() || len(rec.Args) != 1 || !slices.Equal(rec.Runs, []string{r.ID}) ||
		rec.Holder != (engine.Holder{}) {
		t.Fatalf("the record is %+v, want %s of test.op on lab, env:lab:1, done, with one run's arguments and no process", rec, r.ID)
	}

	log, err := r.Records().Log(r.ID)

	want := []string{
		"gate g1: ok", "gate g2: ok", "step a: started", "step a: done", "wait w: done",
		"step b: started", "step b: done", "wait postconditions: done", "post p: ok",
	}

	if err != nil || !slices.Equal(outcomes(log), want) {
		t.Fatalf("Log() = %q, %v, want %q", outcomes(log), err, want)
	}

	for _, o := range log {
		if o.Run != r.ID || o.Time.IsZero() {
			t.Fatalf("the outcome %+v has no time or another run than %s", o, r.ID)
		}
	}

	c, err := r.Records().Model(r.ID, module.Codec([]module.Module{worldModule{}}))
	if err != nil {
		t.Fatalf("Model() = %v, want nil", err)
	}

	keys, ok := c.Part("world").(map[string]bool)
	if !ok || !maps.Equal(keys, map[string]bool{"z": true}) {
		t.Fatalf("the recorded model's part of world is %v, want the world before any step, z alone", c.Part("world"))
	}

	printed := lines(out)
	if printed[len(printed)-1] != "operation "+r.ID+": done" {
		t.Fatalf("the output is %q, want the last line operation %s: done", printed, r.ID)
	}

	entries, err := os.ReadDir(filepath.Join(state, "operations", r.ID))
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}

	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}

	if !slices.Equal(names, []string{"log.jsonl", "model.json", "record.json"}) {
		t.Fatalf("the record's directory holds %q, want log.jsonl, model.json and record.json", names)
	}
}

func TestRefusedLeavesNoRecord(t *testing.T) {
	remote, _, _ := home(t)
	no := func(string) (bool, error) { return false, nil }

	cases := []struct {
		name   string
		target *module.Target
		q      engine.Request
		gate   model.Check
	}{
		{"a failed gate", lab(), engine.Request{}, fails("no")},
		{"a refused confirmation", remote(), engine.Request{Confirm: no}, holds},
		{"a dry run", lab(), engine.Request{DryRun: true}, holds},
	}

	for _, tc := range cases {
		w := newWorld()

		_, r, err := operate(t, tc.target, w, tc.q, func(p *plan.Plan, _ *model.Cluster) {
			p.Gate("g", tc.gate)
			p.Step(plan.Step{Name: "a", Do: w.set("a"), Done: is("a")})
		})
		if tc.q.DryRun != (err == nil) || err != nil && !errors.Is(err, engine.ErrRefused) || w.has("a") {
			t.Fatalf("%s: Operate() = %v and a's Do ran %t, want it refused, or nil for a dry run, and no Do", tc.name, err, w.has("a"))
		}

		records, err := r.Records().List()
		if err != nil || len(records) != 0 {
			t.Fatalf("%s: List() = %+v, %v, want no record", tc.name, records, err)
		}
	}
}

func TestLogSurvivesAKill(t *testing.T) {
	state := t.TempDir()
	id := "20261219-101530-1a2b3c4d"
	dir := writeRecord(t, state, engine.Record{ID: id, Operation: "test.op", Cluster: "env:lab:1", Status: engine.Unfinished})
	records := engine.OpenRecords(state)

	a := `{"time":"2026-12-19T10:15:31Z","run":"20261219-101530-1a2b3c4d","kind":"step","name":"a","outcome":"done"}` + "\n"
	b := `{"time":"2026-12-19T10:15:32Z","run":"20261219-101530-1a2b3c4d","kind":"step","name":"b","outcome":"done"}` + "\n"
	cut := `{"time":"2026`

	err := os.WriteFile(filepath.Join(dir, "log.jsonl"), []byte(a+b+cut), 0o600)
	if err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	log, err := records.Log(id)
	if err != nil || !slices.Equal(outcomes(log), []string{"step a: done", "step b: done"}) {
		t.Fatalf("with its last line cut short Log() = %q, %v, want the two whole lines", outcomes(log), err)
	}

	err = os.WriteFile(filepath.Join(dir, "log.jsonl"), []byte(cut+"\n"+a+b), 0o600)
	if err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	log, err = records.Log(id)
	if err == nil {
		t.Fatalf("with its first line broken Log() = %q, want an error", outcomes(log))
	}

	// A resume after the kill fails again, and the one after it still reads the log.
	state = t.TempDir()
	w := newWorld()
	ranA, fixed := 0, false

	build := func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error {
			ranA++

			return nil
		}})
		p.Step(plan.Step{Name: "b", Do: func(context.Context, *plan.Action) error {
			if !fixed {
				return plan.Final(errors.New("boom"))
			}

			w.put("b")

			return nil
		}, Done: is("b")})
	}

	id = unfinished(t, state, w, build)

	f, err := os.OpenFile(filepath.Join(state, "operations", id, "log.jsonl"), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}

	_, err = f.WriteString(cut)
	if err != nil {
		t.Fatalf("WriteString: %v", err)
	}

	_ = f.Close()

	_, _, err = operateIn(t, state, lab(), w, engine.Request{Intent: intent(build), Resume: id})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("the first resume's Operate() = %v, want boom", err)
	}

	fixed = true

	_, r, err := operateIn(t, state, lab(), w, engine.Request{Intent: intent(build), Resume: id})
	if err != nil || ranA != 1 {
		t.Fatalf("the second resume's Operate() = %v with a's Do run %d times, want nil and once", err, ranA)
	}

	log, err = r.Records().Log(id)

	want := []string{
		"step a: started", "step a: done", "step b: started", "step b: failed",
		"step a: skipped", "step b: started", "step b: failed",
		"step a: skipped", "step b: started", "step b: done",
	}

	if err != nil || !slices.Equal(outcomes(log), want) {
		t.Fatalf("Log() = %q, %v, want %q", outcomes(log), err, want)
	}
}

func TestUnfinished(t *testing.T) {
	state := t.TempDir()
	begin := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)

	for i, rec := range []engine.Record{
		{ID: "20261219-100000-00000001", Cluster: "a", Status: engine.Done},
		{ID: "20261219-100000-00000002", Cluster: "a", Status: engine.Unfinished},
		{ID: "20261219-100000-00000003", Cluster: "b", Status: engine.Unfinished},
	} {
		rec.Operation = "test.op"
		rec.Started = begin.Add(time.Duration(i) * time.Minute)
		writeRecord(t, state, rec)
	}

	records := engine.OpenRecords(state)

	list, err := records.List()

	var ids []string
	for _, rec := range list {
		ids = append(ids, rec.ID)
	}

	want := []string{"20261219-100000-00000003", "20261219-100000-00000002", "20261219-100000-00000001"}
	if err != nil || !slices.Equal(ids, want) {
		t.Fatalf("List() is %q, %v, want %q, newest first", ids, err, want)
	}

	rec, err := records.Unfinished("a")
	if err != nil || rec == nil || rec.ID != "20261219-100000-00000002" {
		t.Fatalf("Unfinished(a) = %+v, %v, want 20261219-100000-00000002", rec, err)
	}

	rec, err = records.Unfinished("c")
	if err != nil || rec != nil {
		t.Fatalf("Unfinished(c) = %+v, %v, want nil", rec, err)
	}

	rec, err = records.Unfinished("")
	if err == nil {
		t.Fatalf("Unfinished(\"\") = %+v, want an error", rec)
	}
}

func TestAbandonAndDelete(t *testing.T) {
	state := t.TempDir()
	id := "20261219-101530-1a2b3c4d"
	dir := writeRecord(t, state, engine.Record{ID: id, Operation: "test.op", Cluster: "env:lab:1", Status: engine.Unfinished})
	records := engine.OpenRecords(state)

	err := records.Delete(id)
	if !errors.Is(err, engine.ErrRefused) || !strings.Contains(err.Error(), "virga operation abandon "+id) {
		t.Fatalf("Delete() of an unfinished record = %v, want ErrRefused naming virga operation abandon %s", err, id)
	}

	holder, err := engine.HolderOf(os.Getpid())
	if err != nil {
		t.Fatalf("HolderOf: %v", err)
	}

	editRecord(t, dir, func(rec *engine.Record) { rec.Holder = holder })

	err = records.Abandon(id)
	if !errors.Is(err, engine.ErrRefused) || !strings.Contains(err.Error(), strconv.Itoa(os.Getpid())) {
		t.Fatalf("Abandon() of a record a live process holds = %v, want ErrRefused naming its PID", err)
	}

	// The record's holder started another time than the live process with its PID.
	editRecord(t, dir, func(rec *engine.Record) { rec.Start++ })

	err = records.Abandon(id)
	if err != nil {
		t.Fatalf("Abandon() of a record whose PID another process has = %v, want nil", err)
	}

	rec, err := records.Get(id)
	if err != nil || rec.Status != engine.Abandoned || rec.Ended.IsZero() {
		t.Fatalf("after Abandon() Get() = %+v, %v, want it abandoned with its end", rec, err)
	}

	err = records.Delete(id)
	if err != nil {
		t.Fatalf("Delete() = %v, want nil", err)
	}

	_, err = os.Stat(dir)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("after Delete() the record's directory is there, %v", err)
	}

	_, err = records.Get(id)
	if !errors.Is(err, engine.ErrNoRecord) {
		t.Fatalf("after Delete() Get() = %v, want ErrNoRecord", err)
	}
}

// blocked starts an operation on lab whose step waits until release is closed, and is its run once the step began, and where Operate's error comes.
func blocked(t *testing.T, release <-chan struct{}) (*engine.Run, <-chan error) {
	t.Helper()

	r, _ := start(t, engine.Options{Target: lab(), Modules: []module.Module{worldModule{w: newWorld()}}})
	began := make(chan struct{})
	ended := make(chan error, 1)

	go func() {
		ended <- r.Operate(t.Context(), engine.Request{Name: "test.op", Intent: intent(func(p *plan.Plan, _ *model.Cluster) {
			p.Step(plan.Step{Name: "wait", Do: func(ctx context.Context, _ *plan.Action) error {
				close(began)

				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}})
		})})
	}()

	select {
	case <-began:
	case err := <-ended:
		t.Fatalf("Operate() = %v before its step began", err)
	}

	return r, ended
}

func TestWaitReturnsWhenTheRecordEnds(t *testing.T) {
	engine.SetWaitInterval(t, 10*time.Millisecond)

	release := make(chan struct{})
	r, ended := blocked(t, release)
	time.AfterFunc(50*time.Millisecond, func() { close(release) })

	rec, err := r.Records().Wait(t.Context(), r.ID, time.Minute)
	if err != nil || rec.Status != engine.Done {
		t.Fatalf("Wait() = %+v, %v, want it done", rec, err)
	}

	err = <-ended
	if err != nil {
		t.Fatalf("Operate() = %v, want nil", err)
	}
}

func TestWaitTimesOut(t *testing.T) {
	engine.SetWaitInterval(t, 10*time.Millisecond)

	release := make(chan struct{})
	r, ended := blocked(t, release)

	defer func() {
		close(release)

		err := <-ended
		if err != nil {
			t.Errorf("Operate() = %v, want nil", err)
		}
	}()

	holder, err := engine.HolderOf(os.Getpid())
	if err != nil {
		t.Fatalf("HolderOf: %v", err)
	}

	rec, err := r.Records().Wait(t.Context(), r.ID, 50*time.Millisecond)
	if !errors.Is(err, engine.ErrRunning) || rec.Status != engine.Unfinished || rec.Holder != holder {
		t.Fatalf("Wait() = %+v, %v, want ErrRunning and the record held by this process", rec, err)
	}
}

func TestWaitOnAFailedOperation(t *testing.T) {
	state := t.TempDir()
	f := &flaky{w: newWorld()}
	id := unfinished(t, state, f.w, f.build)
	begin := time.Now()

	rec, err := engine.OpenRecords(state).Wait(t.Context(), id, time.Minute)
	if err != nil || rec.Status != engine.Unfinished || !strings.Contains(rec.Failure, "boom") || time.Since(begin) > time.Second {
		t.Fatalf("Wait() = %+v, %v after %s, want it unfinished with the failure boom at once", rec, err, time.Since(begin))
	}
}

func TestWaitOnAnOperationWhoseProcessIsGone(t *testing.T) {
	state := t.TempDir()
	id := "20261219-101530-1a2b3c4d"
	dir := writeRecord(t, state, engine.Record{ID: id, Operation: "test.op", Cluster: "env:lab:1", Status: engine.Unfinished})

	exited := exec.Command("true")

	err := exited.Start()
	if err != nil {
		t.Fatalf("starting true: %v", err)
	}

	holder, err := engine.HolderOf(exited.Process.Pid)
	if err != nil {
		t.Fatalf("HolderOf: %v", err)
	}

	err = exited.Wait()
	if err != nil {
		t.Fatalf("running true: %v", err)
	}

	editRecord(t, dir, func(rec *engine.Record) { rec.Holder = holder })
	begin := time.Now()

	rec, err := engine.OpenRecords(state).Wait(t.Context(), id, time.Minute)
	if err != nil || rec.Status != engine.Unfinished || rec.Holder != holder || time.Since(begin) > time.Second {
		t.Fatalf("Wait() = %+v, %v after %s, want it unfinished with the gone process at once", rec, err, time.Since(begin))
	}
}

func TestWaitNoRecord(t *testing.T) {
	_, err := engine.OpenRecords(t.TempDir()).Wait(t.Context(), "20261219-101530-00000000", time.Minute)
	if !errors.Is(err, engine.ErrNoRecord) {
		t.Fatalf("Wait() = %v, want ErrNoRecord", err)
	}
}
