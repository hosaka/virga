package harness

import (
	"encoding/json"
	"io"
	"maps"
	"os"
	"strings"
	"testing"

	"hosaka.cc/virga"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/env"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/runtime"
)

// workingDirectory is the test's, its package's.
func workingDirectory(t *testing.T) string {
	t.Helper()

	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	return dir
}

func TestBindingCarriers(t *testing.T) {
	e := &env.Env{Name: "lab"}

	for _, tc := range []struct {
		name string
		b    Binding
		want runtime.Carrier
	}{
		{"Command(x.sh)", Command("x.sh"), runtime.Command{Path: "x.sh", Dir: workingDirectory(t)}},
		{"ByHand", ByHand, runtime.ByHand{Env: e}},
		{"nil", nil, nil},
	} {
		got, err := carrierOf(tc.b, e)
		if err != nil || got != tc.want {
			t.Errorf("carrierOf(%s) = %#v, %v, want %#v", tc.name, got, err, tc.want)
		}
	}
}

func TestOptionsHaveTheBindings(t *testing.T) {
	s := virga.Setup{Modules: []module.Module{incusos.Module{}, cluster.Module{}}}

	o, err := options(s, Bindings{cluster.PowerOff: Command("testdata/off.sh"), cluster.PowerOn: ByHand, cluster.Remove: nil}, io.Discard)

	want := map[op.Definition]runtime.Command{cluster.PowerOff: {Path: "testdata/off.sh", Dir: workingDirectory(t)}}
	if err != nil || !maps.Equal(o.Bound, want) {
		t.Errorf("options() has %+v bound, %v, want %+v, without what a person carries out", o.Bound, err, want)
	}
}

func TestResumeKeepsThePositionals(t *testing.T) {
	recorded := json.RawMessage(`{"node":"node-1","wipe":[]}`)

	err := samePositionals(recorded, cluster.Join.With(cluster.JoinArgs{Node: "node-2"}))
	if err == nil || !strings.Contains(err.Error(), "positional node") || !strings.Contains(err.Error(), `"node-2"`) {
		t.Errorf("samePositionals(node-2) = %v, want it refused naming the positional node and node-2", err)
	}

	err = samePositionals(recorded, cluster.Join.With(cluster.JoinArgs{Node: "node-1", Wipe: []string{"node-1:data"}}))
	if err != nil {
		t.Errorf("samePositionals(node-1 with a wipe) = %v, want it passed, since a flag may change", err)
	}
}
