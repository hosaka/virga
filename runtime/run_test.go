package runtime_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/runtime"
)

// testModule is a module with an empty part whose diagnosis of every node is diagnosis.
type testModule struct {
	diagnosis module.Diagnosis
}

func (testModule) Name() string {
	return "test"
}

func (testModule) Reads() []string {
	return nil
}

func (testModule) Observe(context.Context, *module.Target, *model.Cluster, json.RawMessage) (any, error) {
	return nil, nil
}

func (testModule) DecodePart([]byte) (any, error) {
	return nil, nil
}

func (testModule) Checks() []model.NamedCheck {
	return nil
}

func (m testModule) Diagnose(context.Context, *module.Target, *model.Cluster, string) module.Diagnosis {
	return m.diagnosis
}

// start starts a run under a new XDG_STATE_HOME with a 20 ms wait interval, printing to the buffer it returns.
func start(t *testing.T, o runtime.Options) (*runtime.Run, *bytes.Buffer) {
	t.Helper()

	t.Setenv("XDG_STATE_HOME", t.TempDir())
	runtime.SetInterval(t, 20*time.Millisecond)

	if o.Target == nil {
		o.Target = &module.Target{Name: "test"}
	}

	out := &bytes.Buffer{}
	if o.Out == nil {
		o.Out = out
	}

	r, err := runtime.Start(o)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	t.Cleanup(func() {
		_ = r.Close()
	})

	return r, out
}

func lines(out *bytes.Buffer) []string {
	return strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
}

func TestEventsAsJSON(t *testing.T) {
	r, out := start(t, runtime.Options{JSON: true})

	err := r.Wait(t.Context(), plan.Wait{Name: "w", Check: reports("a", "a"), Deadline: time.Minute})
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}

	for _, line := range lines(out) {
		var e runtime.Event

		err := json.Unmarshal([]byte(line), &e)
		if err != nil || e.Kind != "wait" || e.Name != "w" || e.Time.IsZero() {
			t.Fatalf("the line %q is the event %+v, %v, want a wait event of w with its time", line, e, err)
		}
	}
}

func TestLines(t *testing.T) {
	r, out := start(t, runtime.Options{})

	_, _ = fmt.Fprintln(r.Lines("install"), "node-1: step 1")

	if out.String() != "install: node-1: step 1\n" {
		t.Fatalf("the output is %q, want the line install: node-1: step 1", out.String())
	}

	r, out = start(t, runtime.Options{JSON: true})

	_, _ = fmt.Fprintln(r.Lines("install"), "node-1: step 1")

	var e runtime.Event

	err := json.Unmarshal(out.Bytes(), &e)
	if err != nil || e.Kind != "install" || e.Message != "node-1: step 1" {
		t.Fatalf("the output %q is the event %+v, %v, want kind install and the message node-1: step 1", out.String(), e, err)
	}
}

func TestRunLog(t *testing.T) {
	node := fake.NewNode(t)

	s := api.Server{}
	s.Environment.ServerName = "node-1"
	s.Environment.ServerVersion = "MARKER"
	node.Handle("/1.0", s)

	cert, key := fake.ClientCertificate(t)
	o := runtime.Options{Target: &module.Target{
		Name:              "test",
		Addresses:         map[string]string{"node-1": node.Addr()},
		ClientCertificate: cert,
		ClientKey:         key,
		Insecure:          true,
	}}

	r, _ := start(t, o)

	c, err := r.Observe(t.Context())
	if err != nil || o.Target.Earlier != c {
		t.Fatalf("Observe() = %v with the target's Earlier %p, want nil and Earlier the model %p", err, o.Target.Earlier, c)
	}

	want := filepath.Join(os.Getenv("XDG_STATE_HOME"), "virga", "runs", r.ID)
	if r.Dir != want {
		t.Fatalf("Dir = %s, want %s", r.Dir, want)
	}

	data, err := os.ReadFile(filepath.Join(r.Dir, "log"))
	if err != nil {
		t.Fatalf("the log: %v", err)
	}

	if !hasRequest(string(data), "GET", node.URL()+"/1.0", "200") || strings.Contains(string(data), "MARKER") {
		t.Fatalf("the log is\n%s\nwant the line of GET %s/1.0 with 200 and its duration, and no response body", data, node.URL())
	}

	time.Sleep(time.Second)

	second, err := runtime.Start(o)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	_ = second.Close()

	if second.ID <= r.ID {
		t.Fatalf("a run started a second later has the ID %s, want one after %s", second.ID, r.ID)
	}
}

func TestSetTarget(t *testing.T) {
	node := fake.NewNode(t)

	s := api.Server{}
	s.Environment.ServerName = "node-1"
	node.Handle("/1.0", s)

	r, err := runtime.Start(runtime.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	t.Cleanup(func() {
		_ = r.Close()
	})

	cert, key := fake.ClientCertificate(t)
	target := &module.Target{
		Name:              "test",
		Addresses:         map[string]string{"node-1": node.Addr()},
		ClientCertificate: cert,
		ClientKey:         key,
		Insecure:          true,
	}

	r.SetTarget(target, nil)

	_, err = r.Observe(t.Context())
	if err != nil {
		t.Fatalf("Observe() after SetTarget = %v, want nil", err)
	}

	data, err := os.ReadFile(filepath.Join(r.Dir, "log"))
	if err != nil {
		t.Fatalf("the log: %v", err)
	}

	if !hasRequest(string(data), "GET", node.URL()+"/1.0", "200") {
		t.Fatalf("the log is\n%s\nwant the line of GET %s/1.0 with 200", data, node.URL())
	}

	defer func() {
		if recover() == nil {
			t.Fatalf("a second SetTarget didn't panic")
		}
	}()

	r.SetTarget(target, nil)
}

func TestEarlierFollowsAnEnvironment(t *testing.T) {
	node := fake.NewNode(t)

	s := api.Server{}
	s.APIExtensions = []string{"clustering"}
	s.Environment.ServerName = "node-1"
	s.Environment.ServerClustered = true
	node.Handle("/1.0", s)
	node.Handle("/1.0/cluster/members", []api.ClusterMember{{ServerName: "node-1", URL: node.URL(), Status: "Online"}})

	cert, key := fake.ClientCertificate(t)
	target := &module.Target{
		Name:              "lab",
		Virtual:           true,
		ID:                "env:lab:1",
		Addresses:         map[string]string{"node-1": node.Addr()},
		ClientCertificate: cert,
		ClientKey:         key,
		Insecure:          true,
	}

	r, _ := start(t, runtime.Options{Target: target})

	formed, err := r.Observe(t.Context())
	if err != nil || formed.Server == nil || target.Earlier != formed {
		t.Fatalf("Observe() = %v with Earlier %p, want the formed model %p as Earlier", err, target.Earlier, formed)
	}

	node.Stop()

	off, err := r.Observe(t.Context())
	if err != nil || off.Server != nil || target.Earlier != off {
		t.Fatalf("with the node stopped Observe() = %v with Earlier %p, want the model without a server %p as Earlier", err, target.Earlier, off)
	}
}

// hasRequest reports whether log has a request's line: its time, method, URL, status and duration.
func hasRequest(log, method, url, status string) bool {
	for line := range strings.Lines(log) {
		fields := strings.Fields(line)
		if len(fields) != 5 || fields[1] != method || fields[2] != url || fields[3] != status {
			continue
		}

		_, timeErr := time.Parse(time.RFC3339, fields[0])
		_, durationErr := time.ParseDuration(fields[4])

		if timeErr == nil && durationErr == nil {
			return true
		}
	}

	return false
}

func TestRunTransportAndLog(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))
	t.Cleanup(srv.Close)

	r, _ := start(t, runtime.Options{})
	client := &http.Client{Transport: r.Transport(http.DefaultTransport)}

	resp, err := client.Get(srv.URL + "/1.0/instances")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}

	_ = resp.Body.Close()

	r.Log("agent node-1: uname", "  Linux")

	data, err := os.ReadFile(filepath.Join(r.Dir, "log"))
	if err != nil {
		t.Fatalf("the log: %v", err)
	}

	log := string(data)
	if !hasRequest(log, "GET", srv.URL+"/1.0/instances", "418") {
		t.Fatalf("the log is\n%s\nwant the line of GET %s/1.0/instances with 418 and its duration", log, srv.URL)
	}

	written := strings.Split(strings.TrimSuffix(log, "\n"), "\n")
	stamp, _, _ := strings.Cut(written[len(written)-2], " ")

	if !strings.HasSuffix(log, "\n"+stamp+" agent node-1: uname\n"+stamp+"   Linux\n") {
		t.Fatalf("the log is\n%s\nwant the lines agent node-1: uname and   Linux with one time", log)
	}
}
