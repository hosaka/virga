package harness

import (
	"encoding/json"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hosaka.cc/virga"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/layerkey"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/topology"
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
		want engine.Carrier
	}{
		{"Command(x.sh)", Command("x.sh"), engine.Command{Path: "x.sh", Dir: workingDirectory(t)}},
		{"ByHand", ByHand, engine.ByHand{Env: e}},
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

	want := map[op.Definition]engine.Command{cluster.PowerOff: {Path: "testdata/off.sh", Dir: workingDirectory(t)}}
	if err != nil || !maps.Equal(o.Bound, want) {
		t.Errorf("options() has %+v bound, %v, want %+v, without what a person carries out", o.Bound, err, want)
	}
}

// booter is a module whose one operation, boot, a command carries out.
type booter struct {
	module.Module

	boot *op.Operation[struct{}]
}

// newBooter is a booter with the command at path.
func newBooter(path string) booter {
	return booter{boot: op.New(op.Spec[struct{}]{Name: "boot", Command: path})}
}

func (booter) Name() string {
	return "booter"
}

func (b booter) Operations() []op.Definition {
	return []op.Definition{b.boot}
}

// uncoded is a layerkey.Coder of no code.
type uncoded struct{}

func (uncoded) Code(roots [][]string) ([][]layerkey.Input, error) {
	return make([][]layerkey.Input, len(roots)), nil
}

func TestAScenarioInASubpackageHasTheBinarysKey(t *testing.T) {
	const command = "scripts/boot.sh"

	repo := repository(t, map[string]string{
		"virga/go.mod":          "module example.test/virga\n",
		"virga/" + command:      "the binary's",
		"virga/deep/" + command: "the package's",
	})

	m := newBooter(command)
	booted := layer.New("booted", layer.Installed, m.boot.With(struct{}{}))

	keyFrom := func(dir string) string {
		t.Helper()

		manifests, err := layerkey.Wanted(booted, layerkey.Data{Topology: topology.Reference(), Dir: dir}, []module.Module{m}, uncoded{})
		if err != nil {
			t.Fatalf("Wanted: %v", err)
		}

		return manifests[2].Key
	}

	// The binary runs in virga, which repository made the working directory.
	want := keyFrom("")

	t.Chdir(filepath.Join(repo, "virga", "deep"))

	o, err := options(virga.Setup{Modules: []module.Module{m}}, nil, io.Discard)
	if err != nil {
		t.Fatalf("options: %v", err)
	}

	got := keyFrom(o.Dir)
	if got != want || keyFrom("") == want {
		t.Errorf("a scenario in virga/deep keys the layer %s with the directory %s, want the binary's %s", got, o.Dir, want)
	}
}

func TestOptionsOutsideAnAdapter(t *testing.T) {
	t.Chdir(t.TempDir())

	for path, want := range map[string]string{
		"":                "",
		"/opt/boot.sh":    "",
		"scripts/boot.sh": "the command scripts/boot.sh of booter.boot is from the adapter's directory: no go.mod in ",
	} {
		modules := []module.Module{incusos.Module{}, cluster.Module{}}
		if path != "" {
			modules = append(modules, newBooter(path))
		}

		o, err := options(virga.Setup{Modules: modules}, nil, io.Discard)
		if (err == nil) != (want == "") || err != nil && !strings.HasPrefix(err.Error(), want) || o.Dir != "" {
			t.Errorf("options() with an operation's command %q has the directory %q, %v, want none and the error %q", path, o.Dir, err, want)
		}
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
