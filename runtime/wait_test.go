package runtime_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/topology"
)

// reports is a check that fails with each of texts in turn, then holds.
func reports(texts ...string) model.Check {
	calls := 0

	return func(*model.Cluster) error {
		calls++
		if calls > len(texts) {
			return nil
		}

		return errors.New(texts[calls-1])
	}
}

func never(*model.Cluster) error {
	return errors.New("node-1 isn't ready yet")
}

func TestWaitHolds(t *testing.T) {
	r, out := start(t, runtime.Options{})

	err := r.Wait(t.Context(), plan.Wait{Name: "w", Check: reports("a", "a"), Deadline: time.Minute})
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}

	want := []string{"wait w: waiting, a", "wait w: done"}
	if !slices.Equal(lines(out), want) {
		t.Fatalf("the output is %q, want %q", lines(out), want)
	}
}

func TestWaitPrintsChanges(t *testing.T) {
	r, out := start(t, runtime.Options{})

	err := r.Wait(t.Context(), plan.Wait{Name: "w", Check: reports("a", "a", "b"), Deadline: time.Minute})
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}

	want := []string{"wait w: waiting, a", "wait w: waiting, b", "wait w: done"}
	if !slices.Equal(lines(out), want) {
		t.Fatalf("the output is %q, want %q", lines(out), want)
	}
}

func TestAWaitWithAProbeObservesNothing(t *testing.T) {
	w := newWorld()
	r, out := start(t, runtime.Options{Target: lab(), Modules: []module.Module{worldModule{w: w}}})
	runtime.SetInterval(t, 10*time.Millisecond)

	asked := 0
	err := r.Wait(t.Context(), plan.Wait{Name: "w", Deadline: time.Second, Probe: func(context.Context, *plan.Action) error {
		asked++
		if asked < 3 {
			return fmt.Errorf("asked %d times", asked)
		}

		return nil
	}})
	if err != nil || w.observed() != 0 || asked != 3 || !slices.Equal(lines(out), []string{"wait w: waiting, asked 1 times", "wait w: waiting, asked 2 times", "wait w: done"}) {
		t.Fatalf("Wait() = %v after %d observations and %d probes, printing %q", err, w.observed(), asked, lines(out))
	}
}

func TestAProbeTheDeadlineCutShortHoldsNothing(t *testing.T) {
	r, out := start(t, runtime.Options{Target: lab()})

	err := r.Wait(t.Context(), plan.Wait{Name: "w", Deadline: 50 * time.Millisecond, Probe: func(ctx context.Context, _ *plan.Action) error {
		<-ctx.Done()

		return nil
	}})
	if !errors.Is(err, runtime.ErrTimeout) || !strings.Contains(err.Error(), "no probe finished within 50ms") || slices.Contains(lines(out), "wait w: done") {
		t.Fatalf("Wait() = %v, printing %q, want ErrTimeout because no probe finished within 50ms", err, lines(out))
	}
}

func TestWaitWontRecover(t *testing.T) {
	r, out := start(t, runtime.Options{Modules: []module.Module{testModule{}}})

	check := func(*model.Cluster) error { return model.WontRecover(errors.New("StandAlone")) }

	err := r.Wait(t.Context(), plan.Wait{Name: "w", Check: check, Deadline: time.Minute})
	if err == nil || !strings.Contains(err.Error(), "StandAlone") {
		t.Fatalf("Wait() = %v, want an error with the reason StandAlone", err)
	}

	if !strings.Contains(out.String(), "failed") || strings.Contains(out.String(), "diagnosis") {
		t.Fatalf("the output is\n%s\nwant the wait failed and no diagnosis", out)
	}
}

func TestAWaitThatFailedSaysHowLongItTook(t *testing.T) {
	runtime.SetSlow(t, 20*time.Millisecond)

	r, out := start(t, runtime.Options{Modules: []module.Module{testModule{}}})

	_ = r.Wait(t.Context(), plan.Wait{Name: "w", Deadline: time.Minute, Check: func(*model.Cluster) error {
		time.Sleep(40 * time.Millisecond)

		return model.WontRecover(errors.New("StandAlone"))
	}})

	if !strings.HasPrefix(out.String(), "wait w: failed, StandAlone, ") || !strings.HasSuffix(strings.TrimSpace(out.String()), "ms") {
		t.Fatalf("the output is\n%s\nwant how long the wait took", out)
	}
}

func TestWaitTimesOutWithTheDiagnosis(t *testing.T) {
	node := fake.NewNode(t)
	node.Stop()

	// A stalled node holds an observation until the deadline cuts it short.
	for _, address := range []string{node.Addr(), fake.Stalled(t)} {
		cert, key := fake.ClientCertificate(t)
		r, out := start(t, runtime.Options{
			Target: &module.Target{
				Name:              "test",
				Addresses:         map[string]string{"node-1": address},
				ClientCertificate: cert,
				ClientKey:         key,
				Insecure:          true,
			},
			Modules: []module.Module{testModule{diagnosis: module.Diagnosis{Lines: []string{"sees nothing"}, Answered: true}}},
		})

		begin := time.Now()

		err := r.Wait(t.Context(), plan.Wait{Name: "w", Check: never, Deadline: 300 * time.Millisecond})
		if !errors.Is(err, runtime.ErrTimeout) || !strings.Contains(err.Error(), "node-1 isn't ready yet") || time.Since(begin) > 2*time.Second {
			t.Fatalf("Wait() on node-1 at %s = %v after %s, want ErrTimeout with the last report within 2s", address, err, time.Since(begin))
		}

		for _, want := range []string{"waiting, node-1 isn't ready yet", "not within 300ms", "diagnosis of", "node-1:", "sees nothing", "log: " + r.Dir} {
			if !strings.Contains(out.String(), want) {
				t.Fatalf("with node-1 at %s the output is\n%s\nwant %q in it", address, out, want)
			}
		}
	}
}

// cancellable observes until its context is done, then fails with the context's error as incusos and cluster do.
type cancellable struct {
	testModule
}

func (cancellable) Observe(ctx context.Context, _ *module.Target, _ *model.Cluster, _ json.RawMessage) (any, error) {
	<-ctx.Done()

	return nil, ctx.Err()
}

func TestWaitDiagnosesTheKnownNodes(t *testing.T) {
	stopped := func() string {
		n := fake.NewNode(t)
		n.Stop()

		return n.Addr()
	}

	stalled := fake.Stalled(t)

	// node-3 is a member, and node-4 only a node of the topology.
	earlier := model.New()
	earlier.Nodes["node-3"] = model.Node{Address: "10.0.0.13:8443"}
	home := &topology.Topology{Name: "home", Nodes: []topology.Node{{Name: "node-4", Address: "10.0.0.14"}}}

	// The module's observation of the environment is cut short, and the core's of the real cluster.
	cases := []struct {
		target *module.Target
		nodes  []string
	}{
		{&module.Target{Name: "test", Addresses: map[string]string{"node-1": stopped(), "node-2": stopped()}}, []string{"node-1", "node-2"}},
		{&module.Target{Name: "test", Entries: []string{"https://" + stalled}}, []string{stalled}},
		{&module.Target{Name: "test", Entries: []string{"https://" + stalled}, Topology: home, Earlier: earlier}, []string{"node-3"}},
	}

	for _, tc := range cases {
		tc.target.ClientCertificate, tc.target.ClientKey = fake.ClientCertificate(t)
		tc.target.Insecure = true

		r, out := start(t, runtime.Options{
			Target:  tc.target,
			Modules: []module.Module{cancellable{testModule{diagnosis: module.Diagnosis{Lines: []string{"sees nothing"}, Answered: true}}}},
		})

		err := r.Wait(t.Context(), plan.Wait{Name: "w", Check: never, Deadline: 300 * time.Millisecond})
		if !errors.Is(err, runtime.ErrTimeout) || !strings.Contains(err.Error(), "no observation finished within 300ms") {
			t.Fatalf("Wait() on %v = %v, want ErrTimeout because no observation finished within 300ms", tc.nodes, err)
		}

		for _, node := range tc.nodes {
			if !strings.Contains(out.String(), "\n"+node+":\n  sees nothing\n") || strings.Contains(out.String(), "context deadline exceeded") {
				t.Fatalf("the wait printed\n%s\nwant the diagnosis of %s and no context error", out, node)
			}
		}

		if strings.Count(out.String(), "sees nothing") != len(tc.nodes) {
			t.Fatalf("the wait printed\n%s\nwant the diagnosis of %v alone", out, tc.nodes)
		}
	}
}

// slowModule takes its time to observe, and its part is node-1's state, unread when the deadline cut the observation short.
type slowModule struct {
	testModule

	took time.Duration
}

func (m slowModule) Observe(ctx context.Context, _ *module.Target, _ *model.Cluster, _ json.RawMessage) (any, error) {
	select {
	case <-time.After(m.took):
		return "isn't ready yet", nil
	case <-ctx.Done():
		return "doesn't answer: " + ctx.Err().Error(), nil
	}
}

func TestWaitKeepsTheLastWholeReport(t *testing.T) {
	r, out := start(t, runtime.Options{Modules: []module.Module{slowModule{took: 60 * time.Millisecond}}})

	check := func(c *model.Cluster) error { return fmt.Errorf("node-1 %s", c.Part("test")) }

	err := r.Wait(t.Context(), plan.Wait{Name: "w", Check: check, Deadline: 250 * time.Millisecond})
	if !errors.Is(err, runtime.ErrTimeout) || !strings.Contains(err.Error(), "node-1 isn't ready yet") {
		t.Fatalf("Wait() = %v, want ErrTimeout with the report of the last whole observation", err)
	}

	var waits []string

	for _, line := range lines(out) {
		if strings.HasPrefix(line, "wait w: ") {
			waits = append(waits, line)
		}
	}

	want := []string{"wait w: waiting, node-1 isn't ready yet", "wait w: failed, not within 250ms"}
	if !slices.Equal(waits, want) {
		t.Fatalf("the wait printed %q, want %q and nothing of the observation the deadline cut short", waits, want)
	}
}

func TestWaitHonoursCancel(t *testing.T) {
	r, out := start(t, runtime.Options{Modules: []module.Module{testModule{}}})

	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)

	begin := time.Now()

	err := r.Wait(ctx, plan.Wait{Name: "w", Check: never, Deadline: time.Minute})
	if !errors.Is(err, context.Canceled) || time.Since(begin) > 500*time.Millisecond {
		t.Fatalf("Wait() = %v after %s, want context.Canceled within 500ms", err, time.Since(begin))
	}

	if strings.Contains(out.String(), "diagnosis") {
		t.Fatalf("the output is\n%s\nwant no diagnosis", out)
	}
}

// remedy is a remedy named unstick that counts its runs and returns fixed and err.
func remedy(runs *int, fixed bool, err error) *plan.Remedy {
	return &plan.Remedy{Name: "unstick", Do: func(context.Context, *plan.Action, *model.Cluster) (bool, error) {
		*runs++

		return fixed, err
	}}
}

func TestWaitRunsItsRemedy(t *testing.T) {
	r, out := start(t, runtime.Options{})
	runtime.SetInterval(t, 10*time.Millisecond)

	runs := 0
	check := func(*model.Cluster) error {
		if runs == 0 {
			return errors.New("stuck")
		}

		return nil
	}

	err := r.Wait(t.Context(), plan.Wait{Name: "w", Check: check, Deadline: time.Minute, Remedy: remedy(&runs, true, nil), Stall: 50 * time.Millisecond})
	if err != nil || runs != 1 {
		t.Fatalf("Wait() = %v with the remedy run %d times, want nil and once", err, runs)
	}

	want := []string{"wait w: waiting, stuck", "wait w: remedy unstick", "wait w: done"}
	if !slices.Equal(lines(out), want) {
		t.Fatalf("the output is %q, want %q", lines(out), want)
	}
}

func TestWaitWhoseRemedyChangesNothing(t *testing.T) {
	r, out := start(t, runtime.Options{Modules: []module.Module{testModule{}}})
	runtime.SetInterval(t, 10*time.Millisecond)

	runs := 0

	err := r.Wait(t.Context(), plan.Wait{Name: "w", Check: never, Deadline: time.Minute, Remedy: remedy(&runs, true, nil), Stall: 50 * time.Millisecond})
	if !errors.Is(err, runtime.ErrStalled) || !strings.Contains(err.Error(), "node-1 isn't ready yet") || runs != 1 {
		t.Fatalf("Wait() = %v with the remedy run %d times, want ErrStalled with the last report and the remedy run once", err, runs)
	}

	for _, want := range []string{"wait w: remedy unstick", "wait w: failed, remedy unstick changed nothing within 50ms", "diagnosis of"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("the output is\n%s\nwant %q in it", out, want)
		}
	}

	// A remedy the cluster refused fails the wait at once with its error.
	r, _ = start(t, runtime.Options{})
	runtime.SetInterval(t, 10*time.Millisecond)

	runs = 0

	err = r.Wait(t.Context(), plan.Wait{Name: "w", Check: never, Deadline: time.Minute, Remedy: remedy(&runs, true, plan.Final(errors.New("boom"))), Stall: 50 * time.Millisecond})
	if err == nil || errors.Is(err, runtime.ErrStalled) || !strings.Contains(err.Error(), "boom") || runs != 1 {
		t.Fatalf("Wait() with a refused remedy = %v with the remedy run %d times, want its error boom after one run", err, runs)
	}
}

func TestWaitGivesItsRemedyTimeToSettle(t *testing.T) {
	var fixedAt time.Time

	// wait runs check with a stall of 50ms and a remedy that fixes something and has settle to work.
	wait := func(check model.Check, deadline, settle time.Duration) (runs int, out fmt.Stringer, err error) {
		r, out := start(t, runtime.Options{})
		runtime.SetInterval(t, 10*time.Millisecond)

		fix := &plan.Remedy{Name: "unstick", Settle: settle, Do: func(context.Context, *plan.Action, *model.Cluster) (bool, error) {
			runs++
			fixedAt = time.Now()

			return true, nil
		}}

		err = r.Wait(t.Context(), plan.Wait{Name: "w", Check: check, Deadline: deadline, Remedy: fix, Stall: 50 * time.Millisecond})

		return runs, out, err
	}

	later := func(*model.Cluster) error {
		if fixedAt.IsZero() || time.Since(fixedAt) < 200*time.Millisecond {
			return errors.New("starting")
		}

		return nil
	}

	runs, _, err := wait(later, time.Minute, time.Second)
	if err != nil || runs != 1 {
		t.Fatalf("Wait() = %v with the remedy run %d times, want nil and once", err, runs)
	}

	runs, out, err := wait(never, time.Minute, 100*time.Millisecond)
	if !errors.Is(err, runtime.ErrStalled) || runs != 1 || !strings.Contains(out.String(), "remedy unstick changed nothing within 100ms") {
		t.Fatalf("Wait() = %v with the remedy run %d times and the output\n%s\nwant ErrStalled after one run, naming 100ms", err, runs, out)
	}

	// The deadline ends the wait before the remedy's time is up.
	runs, _, err = wait(never, time.Second, time.Minute)
	if !errors.Is(err, runtime.ErrTimeout) || errors.Is(err, runtime.ErrStalled) || runs != 1 {
		t.Fatalf("Wait() past its deadline = %v with the remedy run %d times, want ErrTimeout after one run", err, runs)
	}
}

func TestWaitWhoseRemedyFindsNothing(t *testing.T) {
	r, out := start(t, runtime.Options{})
	runtime.SetInterval(t, 10*time.Millisecond)

	runs := 0

	nothing := remedy(&runs, false, nil)
	nothing.Settle = time.Minute // only for a remedy that fixed something

	err := r.Wait(t.Context(), plan.Wait{Name: "w", Check: never, Deadline: 400 * time.Millisecond, Stall: 50 * time.Millisecond, Remedy: nothing})
	if !errors.Is(err, runtime.ErrTimeout) || errors.Is(err, runtime.ErrStalled) || runs < 2 {
		t.Fatalf("Wait() = %v with the remedy run %d times, want ErrTimeout and the remedy run again after each stall", err, runs)
	}

	want := "wait w: remedy unstick\nwait w: remedy unstick found nothing to fix\n"
	if strings.Count(out.String(), want) != runs {
		t.Fatalf("the output is\n%s\nwant %q in it for each of the %d runs", out, want, runs)
	}
}

func TestWaitRestartsTheStall(t *testing.T) {
	r, _ := start(t, runtime.Options{})
	runtime.SetInterval(t, 10*time.Millisecond)

	begin := time.Now()
	check := func(*model.Cluster) error {
		switch took := time.Since(begin); {
		case took < 100*time.Millisecond:
			return errors.New("one")
		case took < 200*time.Millisecond:
			return errors.New("two")
		default:
			return nil
		}
	}

	runs := 0

	err := r.Wait(t.Context(), plan.Wait{Name: "w", Check: check, Deadline: time.Minute, Remedy: remedy(&runs, true, nil), Stall: 150 * time.Millisecond})
	if err != nil || runs != 0 {
		t.Fatalf("Wait() = %v with the remedy run %d times, want nil and never", err, runs)
	}
}

// machine is a virtual node's machine that counts what the diagnosis asks of it.
type machine struct {
	ready          bool
	console        string
	consoleReads   int
	commands       [][]string
	agentQuestions int
}

func (m *machine) AgentReady() (bool, error) {
	m.agentQuestions++

	return m.ready, nil
}

func (m *machine) ConsoleLog() (string, error) {
	m.consoleReads++

	return m.console, nil
}

func (m *machine) Exec(_ context.Context, argv ...string) (string, error) {
	m.commands = append(m.commands, argv)

	return "entry of " + argv[3] + "\n", nil
}

func TestDiagnosisFallsBackToTheMachine(t *testing.T) {
	c := model.New()
	c.Nodes["node-1"] = model.Node{Address: "10.171.4.11:8443"}

	// A line the tail drops, the lines it keeps, then screens with nothing to read.
	console := "scrolled off\r\n" + strings.Repeat("early line\r\n", 39) +
		"\x1b[1m\x1b[37m\x1b[40mIncusOS is starting...\r\n" +
		strings.Repeat("\x1b[2J\x1b[001;001H   \r\n", 40)

	readable := append(slices.Repeat([]string{"early line"}, 39), "IncusOS is starting...")

	diagnose := func(answered, ready bool) (*machine, string) {
		m := &machine{ready: ready, console: console}

		r, out := start(t, runtime.Options{
			Modules: []module.Module{testModule{diagnosis: module.Diagnosis{Lines: []string{"doesn't answer"}, Answered: answered}}},
			Machine: func(string) runtime.Machine { return m },
		})

		r.Diagnose(t.Context(), c)

		return m, out.String()
	}

	m, out := diagnose(false, false)

	_, printed, _ := strings.Cut(out, "  console:\n")

	want := "    " + strings.Join(readable, "\n    ") + "\n"
	if printed != want || len(m.commands) != 0 {
		t.Fatalf("with the agent down the diagnosis is\n%q\nand ran %v, want the console's last readable lines\n%q\nand no command", out, m.commands, want)
	}

	m, out = diagnose(false, true)
	for _, want := range []string{"incus-osd journal, through the agent:", "entry of incus-osd", "incus journal, through the agent:", "entry of incus", "console:"} {
		if !strings.Contains(out, want) {
			t.Fatalf("with the agent up the diagnosis is\n%s\nwant %q in it", out, want)
		}
	}

	if len(m.commands) != 2 || strings.Join(m.commands[0], " ") != "journalctl -b -u incus-osd -n 20 -o cat" {
		t.Fatalf("with the agent up the diagnosis ran %v, want both journals", m.commands)
	}

	m, out = diagnose(true, true)
	if m.consoleReads != 0 || len(m.commands) != 0 || m.agentQuestions != 0 || !strings.Contains(out, "doesn't answer") {
		t.Fatalf("with the node answering the diagnosis is\n%s\nand read the console %d times and ran %v, want only the module's lines", out, m.consoleReads, m.commands)
	}
}

func TestAFailedWaitSaysHowToGoOn(t *testing.T) {
	off := errors.New("node-2 is off")
	fixes := &plan.Remedy{Name: "wake", Do: func(context.Context, *plan.Action, *model.Cluster) (bool, error) { return true, nil }}

	for _, tc := range []struct {
		wait   plan.Wait
		report error
		is     error
		want   string
	}{
		{plan.Wait{Deadline: 50 * time.Millisecond}, off, runtime.ErrTimeout, "the wait's deadline passed, the last report: node-2 is off"},
		{plan.Wait{Deadline: time.Minute, Remedy: fixes, Stall: time.Nanosecond}, off, runtime.ErrStalled, "the wait's remedy changed nothing, the last report: node-2 is off"},
		{plan.Wait{Deadline: time.Minute}, model.WontRecover(off), model.ErrWontRecover, "node-2 is off"},
	} {
		var asked error

		_, r, err := operate(t, lab(), newWorld(), runtime.Request{}, func(p *plan.Plan, _ *model.Cluster) {
			w := tc.wait
			w.Name = "w"
			w.Probe = func(context.Context, *plan.Action) error { return tc.report }
			w.OnFailure = func(report error) string {
				asked = report

				return "node-3 is a member already"
			}

			p.Wait(w)
		})

		want := fmt.Sprintf("wait w: %s. node-3 is a member already. Operation %s is unfinished. Go on with virga operation resume %s, or give it up with virga operation abandon %s", tc.want, r.ID, r.ID, r.ID)
		if !errors.Is(err, tc.is) || err.Error() != want {
			t.Errorf("Operate() = %v, want %v as\n%s", err, tc.is, want)
		}

		if !errors.Is(asked, off) {
			t.Errorf("the wait that ended by %v was asked how to go on after %v, want %v", tc.is, asked, off)
		}
	}
}

func TestAFailedWaitWithNothingToSayAddsNothing(t *testing.T) {
	_, r, err := operate(t, lab(), newWorld(), runtime.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Wait(plan.Wait{
			Name:      "w",
			Probe:     func(context.Context, *plan.Action) error { return errors.New("node-2 is off") },
			Deadline:  50 * time.Millisecond,
			OnFailure: func(error) string { return "" },
		})
	})

	want := fmt.Sprintf("wait w: the wait's deadline passed, the last report: node-2 is off. Operation %s is unfinished. Go on with virga operation resume %s, or give it up with virga operation abandon %s", r.ID, r.ID, r.ID)
	if !errors.Is(err, runtime.ErrTimeout) || err.Error() != want {
		t.Fatalf("Operate() = %v, want ErrTimeout as\n%s", err, want)
	}
}

func TestResumeAfterTheLastWaitTimedOut(t *testing.T) {
	var ran, asked atomic.Int32

	state, w := t.TempDir(), newWorld()

	build := func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "join", Do: func(ctx context.Context, a *plan.Action) error {
			ran.Add(1)

			return w.set("joined")(ctx, a)
		}, Done: is("joined")})
		p.Wait(plan.Wait{Name: "peers", Probe: w.probed("reached", &asked), Deadline: 50 * time.Millisecond})
	}

	_, r, err := operateIn(t, state, lab(), w, runtime.Request{Intent: intent(build)})
	if !errors.Is(err, runtime.ErrTimeout) || ran.Load() != 1 {
		t.Fatalf("Operate() = %v with the step run %d times, want ErrTimeout and 1", err, ran.Load())
	}

	id := r.ID

	w.put("reached")

	out, r, err := operateIn(t, state, lab(), w, runtime.Request{Intent: intent(build), Resume: id})
	if err != nil || ran.Load() != 1 {
		t.Fatalf("the resume's Operate() = %v with the step run %d times in all, want nil and 1", err, ran.Load())
	}

	want := []string{"plan test.op on lab: 0 nodes", "  no step to do, 1 done already", "step join: done already", "wait peers: to do", "operation " + id + ": started", "step join: done already", "wait peers: done", "operation " + id + ": done"}
	if !slices.Equal(lines(out), want) {
		t.Fatalf("the resume's output is %q, want %q", lines(out), want)
	}

	rec, err := r.Records().Get(id)
	if err != nil || rec.Status != runtime.Done {
		t.Fatalf("Get() = %+v, %v, want it done", rec, err)
	}
}
