package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

// fakeTB is a testing.TB that keeps its output and what it fails with. Its Fatal ends the goroutine, as testing.T's does.
type fakeTB struct {
	testing.TB

	out    bytes.Buffer
	failed []string
}

func (f *fakeTB) Output() io.Writer {
	return &f.out
}

func (f *fakeTB) Fatal(args ...any) {
	f.failed = append(f.failed, fmt.Sprint(args...))
	runtime.Goexit()
}

func (f *fakeTB) Fatalf(format string, args ...any) {
	f.Fatal(fmt.Sprintf(format, args...))
}

// refusal is what Start fails with for s and l. INCUS_CONF is an empty directory, so a Start that got as far as connecting fails saying no remote is there.
func refusal(t *testing.T, s virga.Setup, l layer.Layer) string {
	t.Helper()
	t.Setenv("INCUS_CONF", t.TempDir())

	f := &fakeTB{TB: t}
	done := make(chan struct{})

	// Fatal ends the goroutine it is called on.
	go func() {
		defer close(done)
		Start(f, s, l, nil)
	}()

	<-done

	if len(f.failed) == 0 {
		t.Fatal("Start didn't fail")
	}

	return f.failed[0]
}

func TestStartRefusesAZeroLayer(t *testing.T) {
	got := refusal(t, virga.Setup{Topology: topology.Reference()}, layer.Layer{})
	if !strings.Contains(got, "cluster.Clustered") {
		t.Errorf("Start failed with %q, want it to name cluster.Clustered before connecting", got)
	}
}

func TestStartRefusesAnUnknownSection(t *testing.T) {
	top := topology.Reference()
	top.Modules["linstor"] = map[string]any{}

	got := refusal(t, virga.Setup{Modules: []module.Module{incusos.Module{}, cluster.Module{}}, Topology: top}, layer.Installed)
	if !strings.Contains(got, "linstor") {
		t.Errorf("Start failed with %q, want it to name linstor before connecting", got)
	}
}

func TestOutputGoesToTheCall(t *testing.T) {
	first, second := &fakeTB{TB: t}, &fakeTB{TB: t}
	o := &output{w: first.Output()}

	restore := o.to(first)
	_, _ = fmt.Fprintln(o, "during the first call")
	restore()

	restore = o.to(second)
	_, _ = fmt.Fprintln(o, "during the second call")
	restore()

	_, _ = fmt.Fprintln(o, "after both")

	want := "during the first call\nafter both\n"
	if first.out.String() != want {
		t.Errorf("the test that called Start got %q, want %q", first.out.String(), want)
	}

	want = "during the second call\n"
	if second.out.String() != want {
		t.Errorf("the second test got %q, want %q", second.out.String(), want)
	}
}

func TestVariablesFor(t *testing.T) {
	top := topology.Reference()

	for _, name := range []string{"VIRGA_ENV", "VIRGA_RELEASE", "VIRGA_CHANNEL", "VIRGA_POOL", "VIRGA_SECUREBOOT", "VIRGA_REUSE_STALE", "VIRGA_REPLACE"} {
		t.Setenv(name, "")
	}

	v, err := variablesFor(top)
	if err != nil || v != (variables{env: top.Name, findSecureBoot: true}) {
		t.Fatalf("unset: %+v, %v", v, err)
	}

	t.Setenv("VIRGA_ENV", "lab")
	t.Setenv("VIRGA_RELEASE", "1")
	t.Setenv("VIRGA_POOL", "fast")
	t.Setenv("VIRGA_SECUREBOOT", "true")
	t.Setenv("VIRGA_REUSE_STALE", "1")
	t.Setenv("VIRGA_REPLACE", "true")

	want := variables{env: "lab", release: "1", settings: env.Settings{Pool: "fast", SecureBoot: true}, reuseStale: true, replace: true}

	v, err = variablesFor(top)
	if err != nil || v != want {
		t.Fatalf("set: %+v, %v, want %+v", v, err, want)
	}

	for _, name := range []string{"VIRGA_REUSE_STALE", "VIRGA_REPLACE"} {
		t.Setenv(name, "maybe")

		_, err = variablesFor(top)
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Fatalf("maybe: %v, want an error naming %s", err, name)
		}

		t.Setenv(name, "")
	}
}

func TestVariablesHaveTheChannel(t *testing.T) {
	t.Setenv("VIRGA_CHANNEL", "daily")

	v, err := variablesFor(topology.Reference())
	if err != nil || v.channel != "daily" {
		t.Fatalf("VIRGA_CHANNEL=daily: channel %q, %v, want daily", v.channel, err)
	}
}

func TestVariablesRefuseLocal(t *testing.T) {
	t.Setenv("VIRGA_ENV", "local")

	_, err := variablesFor(topology.Reference())
	if err == nil || !strings.Contains(err.Error(), "can't be named local") {
		t.Fatalf("VIRGA_ENV=local: %v, want an error naming local", err)
	}
}

// statused is a module with a status, which counts its observations and fails them or the status's Observe.
type statused struct {
	observed         int
	observing, reads error
	target           *module.Target
}

func (*statused) Name() string { return "statused" }

func (*statused) Reads() []string { return nil }

func (s *statused) Observe(context.Context, *module.Target, *model.Cluster, json.RawMessage) (any, error) {
	s.observed++

	return "", s.observing
}

func (*statused) DecodePart([]byte) (any, error) { return "", nil }

func (s *statused) Status() module.Status {
	return module.Status{
		Columns: []module.Column{{Header: "PART", Value: func(c *model.Cluster, _ string) string {
			return fmt.Sprint(c.Part("statused"))
		}}},
		Lines: func(_ *model.Cluster, loaded []module.Module) []module.Line {
			return []module.Line{{Label: "loaded", Text: strings.Join(names(loaded), " ")}}
		},
		Observe: func(_ context.Context, t *module.Target, c *model.Cluster) error {
			s.target = t
			c.SetPart("statused", "read")

			return s.reads
		},
	}
}

// dependent is a module that is observed after statused.
type dependent struct{ module.Module }

func (dependent) Name() string { return "dependent" }

func (dependent) Reads() []string { return []string{"statused"} }

func TestStatusObservesAndRunsTheStatusesObserve(t *testing.T) {
	for _, tc := range []struct {
		name string
		m    statused
		want string // what the test fails with, and "" for a report
	}{
		{name: "read"},
		{name: "unobserved", m: statused{observing: errors.New("no part")}, want: "observing the cluster: module statused: no part"},
		{name: "unread", m: statused{reads: errors.New("no offers")}, want: "reading what the status needs: no offers"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &tc.m
			c, _ := losing(t, true, nil)
			c.modules = []module.Module{dependent{}, m}

			r, err := engine.Start(engine.Options{StateDir: t.TempDir(), Out: c.out, Target: c.run.Target(), Modules: c.modules})
			if err != nil {
				t.Fatalf("Start: %v", err)
			}

			t.Cleanup(func() { _ = r.Close() })
			c.run = r

			var report module.Report

			f := &fakeTB{TB: t}
			done := make(chan struct{})

			// Fatal ends the goroutine it is called on.
			go func() {
				defer close(done)
				report = c.Status(f, m)
			}()

			<-done

			failure := strings.Join(f.failed, "\n")

			if tc.want != "" {
				if !strings.HasPrefix(failure, tc.want+"\nlog: ") {
					t.Errorf("Status failed with %q, want %q and the run's log", failure, tc.want)
				}

				return
			}

			if failure != "" || m.observed != 1 || m.target != r.Target() {
				t.Fatalf("Status failed with %q after %d observations, its Observe got %p, want no failure, 1 and %p", failure, m.observed, m.target, r.Target())
			}

			// The rows have what the status's Observe read, and the lines the modules as they are observed.
			if len(report.Rows) == 0 || report.Rows[0][1] != "read" || !reflect.DeepEqual(report.Text("loaded"), []string{"statused dependent"}) {
				t.Errorf("Status returned %+v", report)
			}
		})
	}
}

// noting is a statused module with a line for virga status.
type noting struct{ *statused }

func (noting) Differences(c *model.Cluster) []module.Line {
	return []module.Line{{Label: "differs", Text: fmt.Sprint(c.Part("statused"))}}
}

func TestDifferencesObservesTheCluster(t *testing.T) {
	for _, tc := range []struct {
		name      string
		observing error
		want      string // what the test fails with, and "" for the lines
	}{
		{name: "read"},
		{name: "unobserved", observing: errors.New("no part"), want: "observing the cluster: module statused: no part"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := losing(t, true, nil)
			c.modules = []module.Module{noting{&statused{observing: tc.observing}}}

			r, err := engine.Start(engine.Options{StateDir: t.TempDir(), Out: c.out, Target: c.run.Target(), Modules: c.modules})
			if err != nil {
				t.Fatalf("Start: %v", err)
			}

			t.Cleanup(func() { _ = r.Close() })
			c.run = r

			var lines []module.Line

			f := &fakeTB{TB: t}
			done := make(chan struct{})

			// Fatal ends the goroutine it is called on.
			go func() {
				defer close(done)
				lines = c.Differences(f)
			}()

			<-done

			failure := strings.Join(f.failed, "\n")

			if tc.want != "" {
				if !strings.HasPrefix(failure, tc.want+"\nlog: ") {
					t.Errorf("Differences failed with %q, want %q and the run's log", failure, tc.want)
				}

				return
			}

			want := []module.Line{{Label: "differs", Text: ""}}
			if failure != "" || !slices.Equal(lines, want) {
				t.Errorf("Differences = %v and failed with %q, want %v", lines, failure, want)
			}
		})
	}
}
