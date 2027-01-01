package layerkey_test

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/internal/layerkey"
	"hosaka.cc/virga/internal/stagedcopy"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/topology"
)

// fakeCoder gives one input per root, "package <root>" with its hash in hashes or h0, or fails with err. It counts its calls in calls when that is set.
type fakeCoder struct {
	hashes map[string]string
	err    error
	calls  *int
}

func (c fakeCoder) Code(roots [][]string) ([][]layerkey.Input, error) {
	if c.calls != nil {
		*c.calls++
	}

	if c.err != nil {
		return nil, c.err
	}

	codes := make([][]layerkey.Input, len(roots))
	for i := range roots {
		for _, root := range roots[i] {
			codes[i] = append(codes[i], layerkey.Input{Name: "package " + root, Hash: cmp.Or(c.hashes[root], "h0")})
		}
	}

	return codes, nil
}

// byName puts each module in a package of its own, example.test/<its name>.
func byName(m module.Module) string {
	return "example.test/" + m.Name()
}

// clustered is a layer on installed built by m's bootstrap on pool, which h takes part in, among the modules m, h and x.
func clustered(pool string) (layer.Layer, []module.Module) {
	bootstrap := operation("bootstrap", "h")
	modules := []module.Module{mod{name: "m", ops: []op.Definition{bootstrap}}, mod{name: "h"}, mod{name: "x"}}

	return layer.New("clustered", layer.Installed, bootstrap.With(args{Pool: pool})), modules
}

// data is the reference topology with a section for m and one for x, on release 202612010000.
func data() layerkey.Data {
	t := topology.Reference()
	t.Release = "202612010000"
	t.Modules = map[string]any{"m": map[string]any{"pool": "local"}, "x": map[string]any{"pool": "remote"}}

	return layerkey.Data{Topology: t, Release: "202612010000", Host: map[string]any{"pool": "default", "secureboot": true}}
}

// user is a mod that works on the staged copy.
type user struct{ mod }

func (user) StagedCopy() {}

// staged is clustered, platform on it built by u's apply, which works on the staged copy, and top on that built by m's join.
func staged() (top, platform layer.Layer, modules []module.Module) {
	below, modules := clustered("local")
	apply, join := operation("apply"), operation("join")
	modules[0] = mod{name: "m", ops: append(modules[0].(mod).ops, join)}
	modules = append(modules, user{mod{name: "u", ops: []op.Definition{apply}}})
	platform = layer.New("platform", below, apply.With(args{}))

	return layer.New("top", platform, join.With(args{})), platform, modules
}

// stagedFile is data whose staged copy is main.tf with hash, built by the package example.test/x/virga. It counts its calls in calls.
func stagedFile(hash string, calls *int) layerkey.Data {
	d := data()
	d.Staged = func() ([]layerkey.Input, []string, error) {
		*calls++

		return []layerkey.Input{{Name: "file main.tf", Hash: hash}}, []string{"example.test/x/virga"}, nil
	}

	return d
}

func names(m layerkey.Manifest) []string {
	var names []string
	for _, in := range m.Inputs {
		names = append(names, in.Name)
	}

	return names
}

func wanted(t *testing.T, l layer.Layer, d layerkey.Data, modules []module.Module, code layerkey.Coder) []layerkey.Manifest {
	t.Helper()

	manifests, err := layerkey.Wanted(l, d, modules, code)
	if err != nil {
		t.Fatalf("Wanted(%s) = %v", l.Name(), err)
	}

	return manifests
}

func TestWantedChain(t *testing.T) {
	layerkey.SetPackageOf(t, byName)

	l, modules := clustered("local")
	manifests := wanted(t, l, data(), modules, fakeCoder{})

	want := []struct {
		layer, below, release string
		inputs                []string
	}{
		{"empty", "", "", []string{"the topology", "the host settings", "package hosaka.cc/virga/internal/env"}},
		{"installed", "empty", "202612010000", []string{"the release", "the modules' applications", "package hosaka.cc/virga/internal/install"}},
		{"clustered", "installed", "202612010000", []string{
			"the arguments of m.bootstrap", "the section of module m", "package example.test/h", "package example.test/m",
		}},
	}

	if len(manifests) != len(want) {
		t.Fatalf("Wanted(clustered) = %d manifests, want %d", len(manifests), len(want))
	}

	belowKey := ""
	for i, m := range manifests {
		w := want[i]
		if m.Layer != w.layer || m.Below != w.below || m.BelowKey != belowKey || m.Key == "" || m.Release != w.release || !slices.Equal(names(m), w.inputs) {
			t.Errorf("manifest %d = %s on %s %q, key %q, release %q, inputs %q, want %s on %s %q, a key, release %q, inputs %q",
				i, m.Layer, m.Below, m.BelowKey, m.Key, m.Release, names(m), w.layer, w.below, belowKey, w.release, w.inputs)
		}

		belowKey = m.Key
	}
}

func TestWantedAsksForItsCodeOnce(t *testing.T) {
	layerkey.SetPackageOf(t, byName)

	calls := 0
	l, modules := clustered("local")
	manifests := wanted(t, l, data(), modules, fakeCoder{calls: &calls})

	if calls != 1 {
		t.Errorf("Wanted(clustered) asked for its code %d times, want once", calls)
	}

	want := [][]string{
		{"the topology", "the host settings", "package hosaka.cc/virga/internal/env"},
		{"the release", "the modules' applications", "package hosaka.cc/virga/internal/install"},
		{"the arguments of m.bootstrap", "the section of module m", "package example.test/h", "package example.test/m"},
	}

	for i, m := range manifests {
		if !slices.Equal(names(m), want[i]) {
			t.Errorf("%s's inputs = %q, want %q", m.Layer, names(m), want[i])
		}
	}
}

func TestWantedRefusesDataWithoutATopology(t *testing.T) {
	l, modules := clustered("local")

	_, err := layerkey.Wanted(l, layerkey.Data{Release: "x"}, modules, fakeCoder{})
	if err == nil || !strings.Contains(err.Error(), "topology") {
		t.Errorf("Wanted with no topology = %v, want an error about the topology", err)
	}
}

func TestWantedTakesAModulesPackageFromItsType(t *testing.T) {
	bootstrap := operation("bootstrap", "h")
	modules := []module.Module{mod{name: "m", ops: []op.Definition{bootstrap}}, &mod{name: "h"}}
	manifests := wanted(t, layer.New("clustered", layer.Installed, bootstrap.With(args{})), data(), modules, fakeCoder{})

	got := names(manifests[2])
	want := []string{"the arguments of m.bootstrap", "the section of module m", "package hosaka.cc/virga/internal/layerkey_test"}

	if !slices.Equal(got, want) {
		t.Errorf("clustered's inputs with a module and a pointer to one = %q, want %q", got, want)
	}
}

func TestKeyChangesWithEachInput(t *testing.T) {
	layerkey.SetPackageOf(t, byName)

	// setup is what Wanted takes for clustered.
	type setup struct {
		pool string
		data layerkey.Data
		code fakeCoder
	}

	keys := func(s setup) []string {
		l, modules := clustered(s.pool)

		var keys []string
		for _, m := range wanted(t, l, s.data, modules, s.code) {
			keys = append(keys, m.Key)
		}

		return keys
	}

	before := keys(setup{pool: "local", data: data()})

	for _, tc := range []struct {
		name    string
		change  func(s *setup)
		changed []bool // empty's, installed's and clustered's
	}{
		{"another release", func(s *setup) { s.data.Release = "202612020000" }, []bool{false, true, true}},
		{"another node count", func(s *setup) { s.data.Topology.Nodes = s.data.Topology.Nodes[:2] }, []bool{true, true, true}},
		{"other host settings", func(s *setup) { s.data.Host = map[string]any{"pool": "other"} }, []bool{true, true, true}},
		{"another section of m", func(s *setup) { s.data.Topology.Modules["m"] = map[string]any{"pool": "other"} }, []bool{false, false, true}},
		{"another topology release", func(s *setup) { s.data.Topology.Release = "202612020000" }, []bool{false, false, false}},
		{"other arguments", func(s *setup) { s.pool = "other" }, []bool{false, false, true}},
		{"another hash of h's package", func(s *setup) { s.code.hashes = map[string]string{"example.test/h": "h1"} }, []bool{false, false, true}},
		{"another hash of install", func(s *setup) { s.code.hashes = map[string]string{"hosaka.cc/virga/internal/install": "h1"} }, []bool{false, true, true}},
		{"the same inputs", func(*setup) {}, []bool{false, false, false}},
	} {
		s := setup{pool: "local", data: data()}
		tc.change(&s)

		after := keys(s)
		for i := range before {
			if (after[i] != before[i]) != tc.changed[i] {
				t.Errorf("%s: key %d %s to %s, want changed %t", tc.name, i, before[i], after[i], tc.changed[i])
			}
		}
	}
}

// seeder is a mod that seeds incus-linstor on every node.
type seeder struct{ mod }

func (seeder) Seeds(*topology.Topology, string) module.Seeds {
	return module.Seeds{Applications: []string{"incus-linstor"}}
}

func TestInstalledIsKeyedByTheModulesApplications(t *testing.T) {
	without := wanted(t, layer.Installed, data(), []module.Module{mod{name: "m"}}, fakeCoder{})
	with := wanted(t, layer.Installed, data(), []module.Module{seeder{mod{name: "m"}}}, fakeCoder{})

	if with[0].Key != without[0].Key {
		t.Errorf("empty's key is %s with a module that seeds an application and %s without, want the same", with[0].Key, without[0].Key)
	}

	changed := layerkey.Diff(without[1], with[1])
	if with[1].Key == without[1].Key || !slices.Equal(changed, []string{"the modules' applications changed"}) {
		t.Errorf("installed's key is %s with a module that seeds an application and %s without, what changed %q, want another key for the applications alone", with[1].Key, without[1].Key, changed)
	}
}

// wired is a mod that needs network interfaces on every node.
type wired struct {
	mod
	interfaces []string
}

func (w wired) Seeds(*topology.Topology, string) module.Seeds {
	return module.Seeds{Interfaces: w.interfaces}
}

func TestInstalledIsKeyedByTheInterface(t *testing.T) {
	without := wanted(t, layer.Installed, data(), []module.Module{mod{name: "m"}}, fakeCoder{})
	with := wanted(t, layer.Installed, data(), []module.Module{wired{mod{name: "m"}, []string{"lan"}}}, fakeCoder{})
	uplink := wanted(t, layer.Installed, data(), []module.Module{wired{mod{name: "m"}, []string{"uplink"}}}, fakeCoder{})

	if with[0].Key != without[0].Key {
		t.Errorf("empty's key is %s with a module that names an interface and %s without, want the same", with[0].Key, without[0].Key)
	}

	changed := layerkey.Diff(without[1], with[1])
	if with[1].Key == without[1].Key || len(changed) != 1 || !strings.Contains(changed[0], "the interface") {
		t.Errorf("installed's key is %s with a module that names lan and %s without, what changed %q, want another key for the interface alone", with[1].Key, without[1].Key, changed)
	}

	if uplink[1].Key != without[1].Key {
		t.Errorf("installed's key is %s with a module that names uplink and %s without, want the same", uplink[1].Key, without[1].Key)
	}
}

func TestInstalledRefusesTwoInterfaces(t *testing.T) {
	modules := []module.Module{wired{mod{name: "m"}, []string{"br0", "br1"}}}
	want := "layer installed: the modules name the interfaces br0 and br1 for node-1, and a virtual node has one interface"

	manifests, err := layerkey.Wanted(layer.Installed, data(), modules, fakeCoder{})
	if err == nil || err.Error() != want || manifests != nil {
		t.Errorf("Wanted = %d manifests, %v, want none and %q", len(manifests), err, want)
	}
}

// numbered is a mod that needs the interface br0 on node-1 and br1 on every other node.
type numbered struct{ mod }

func (numbered) Seeds(_ *topology.Topology, node string) module.Seeds {
	if node == "node-1" {
		return module.Seeds{Interfaces: []string{"br0"}}
	}

	return module.Seeds{Interfaces: []string{"br1"}}
}

func TestInstalledRefusesAnInterfaceThatDiffersByNode(t *testing.T) {
	want := "layer installed: the modules name the interface br0 for node-1 and br1 for node-2, and the nodes of a virtual environment have one name for it"

	manifests, err := layerkey.Wanted(layer.Installed, data(), []module.Module{numbered{mod{name: "m"}}}, fakeCoder{})
	if err == nil || err.Error() != want || manifests != nil {
		t.Errorf("Wanted = %d manifests, %v, want none and %q", len(manifests), err, want)
	}
}

func TestWantedIncludesThePowerModule(t *testing.T) {
	layerkey.SetPackageOf(t, byName)

	bootstrap := operation("bootstrap")
	poweroff := operation("poweroff", "q")
	poweron := operation("poweron")
	p := power{mod: mod{name: "p", ops: []op.Definition{poweroff, poweron}}, off: poweroff.With(args{}), on: poweron.With(args{})}
	modules := []module.Module{mod{name: "m", ops: []op.Definition{bootstrap}}, p, mod{name: "q"}}

	manifests := wanted(t, layer.New("clustered", layer.Installed, bootstrap.With(args{})), data(), modules, fakeCoder{})

	got := names(manifests[2])
	want := []string{
		"the arguments of m.bootstrap", "the section of module m", "package example.test/m", "package example.test/p", "package example.test/q",
	}

	if !slices.Equal(got, want) {
		t.Errorf("clustered's inputs = %q, want %q", got, want)
	}
}

func TestWantedWithUnknownCode(t *testing.T) {
	l, modules := clustered("local")
	unknown := fmt.Errorf("%w: it is a development build run outside its source", layerkey.ErrUnknownCode)

	manifests, err := layerkey.Wanted(l, data(), modules, fakeCoder{err: unknown})
	if !errors.Is(err, layerkey.ErrUnknownCode) {
		t.Errorf("Wanted = %v, want ErrUnknownCode", err)
	}

	if len(manifests) != 3 {
		t.Fatalf("Wanted = %d manifests, want 3", len(manifests))
	}

	for _, m := range manifests {
		if m.Key != "" || m.BelowKey != "" {
			t.Errorf("%s's key = %q on %q, want none", m.Layer, m.Key, m.BelowKey)
		}
	}
}

func TestWantedTakesTheStagedCopy(t *testing.T) {
	layerkey.SetPackageOf(t, byName)

	calls := 0
	_, platform, modules := staged()
	before := wanted(t, platform, stagedFile("f0", &calls), modules, fakeCoder{})

	for _, m := range before {
		got := names(m)
		takes := m.Layer == "platform"

		if slices.Contains(got, "file main.tf") != takes || slices.Contains(got, "package example.test/x/virga") != takes {
			t.Errorf("%s's inputs = %q, want the file and its package %t", m.Layer, got, takes)
		}
	}

	after := wanted(t, platform, stagedFile("f1", &calls), modules, fakeCoder{})
	if after[2].Key != before[2].Key || after[3].Key == before[3].Key {
		t.Errorf("keys after an edit to main.tf: clustered %s to %s, platform %s to %s, want only platform's changed",
			before[2].Key, after[2].Key, before[3].Key, after[3].Key)
	}

	inOrder := func(names ...string) string {
		d := data()
		d.Staged = func() ([]layerkey.Input, []string, error) {
			var files []layerkey.Input
			for _, name := range names {
				files = append(files, layerkey.Input{Name: name, Hash: "f0"})
			}

			return files, nil, nil
		}

		return wanted(t, platform, d, modules, fakeCoder{})[3].Key
	}

	if inOrder("file a.tf", "file b.tf") != inOrder("file b.tf", "file a.tf") {
		t.Errorf("platform's key changed with the order of the staged files")
	}

	calls = 0
	l, modules := clustered("local")
	wanted(t, l, stagedFile("f0", &calls), modules, fakeCoder{})

	if calls != 0 {
		t.Errorf("Wanted(clustered) asked for the staged copy %d times, want none", calls)
	}
}

// opener is a mod whose part in an operation has a hook that the module named answerer answers.
type opener struct {
	mod
	answerer string
}

func (o opener) TakesPartThrough(_ op.Definition, m module.Module) bool {
	return m.Name() == o.answerer
}

func TestWantedTakesAModuleThatTakesPartThroughAnother(t *testing.T) {
	layerkey.SetPackageOf(t, byName)

	l, modules := clustered("local")
	modules[1] = opener{mod: modules[1].(mod), answerer: "u"}
	calls := 0

	for _, tc := range []struct {
		answers module.Module
		want    []string
	}{
		{mod{name: "u"}, []string{"package example.test/h", "package example.test/m", "package example.test/u"}},
		{user{mod{name: "u"}}, []string{"file main.tf", "package example.test/h", "package example.test/m", "package example.test/u", "package example.test/x/virga"}},
	} {
		got := names(wanted(t, l, stagedFile("f0", &calls), append(modules[:3:3], tc.answers), fakeCoder{})[2])
		want := append([]string{"the arguments of m.bootstrap", "the section of module m"}, tc.want...)

		if !slices.Equal(got, want) {
			t.Errorf("clustered's inputs with the module %T = %q, want %q", tc.answers, got, want)
		}
	}
}

func TestWantedAsksForTheStagedCopyOnce(t *testing.T) {
	calls := 0
	_, platform, modules := staged()
	again := operation("apply_again")
	modules = append(modules, user{mod{name: "v", ops: []op.Definition{again}}})

	wanted(t, layer.New("applied", platform, again.With(args{})), stagedFile("f0", &calls), modules, fakeCoder{})

	if calls != 1 {
		t.Errorf("Wanted(applied) asked for the staged copy %d times, want once", calls)
	}
}

func TestWantedWithoutASeam(t *testing.T) {
	_, platform, modules := staged()

	_, err := layerkey.Wanted(platform, data(), modules, fakeCoder{})

	want := "layer platform: module u works on a copy of the repository, and the setup doesn't describe that copy. Set Seam in virga/main.go"
	if err == nil || err.Error() != want || errors.Is(err, layerkey.ErrNoStagedCopy) {
		t.Errorf("Wanted without a seam = %v, want %s", err, want)
	}
}

func TestWantedPassesOnAStagingRefusal(t *testing.T) {
	top, _, modules := staged()
	calls := 0
	before := wanted(t, top, stagedFile("f0", &calls), modules, fakeCoder{})

	d := data()
	d.Staged = func() ([]layerkey.Input, []string, error) {
		return nil, nil, fmt.Errorf("%w: /tmp/x", stagedcopy.ErrNotACheckout)
	}

	manifests, err := layerkey.Wanted(top, d, modules, fakeCoder{})
	if !errors.Is(err, layerkey.ErrNoStagedCopy) || !errors.Is(err, stagedcopy.ErrNotACheckout) || !strings.HasPrefix(err.Error(), "layer platform: ") {
		t.Errorf("Wanted = %v, want ErrNoStagedCopy and ErrNotACheckout of layer platform", err)
	}

	if len(manifests) != 5 {
		t.Fatalf("Wanted = %d manifests, want 5", len(manifests))
	}

	if manifests[2].Key != before[2].Key || manifests[3].Key != "" || manifests[4].Key != "" {
		t.Errorf("keys of clustered, platform and top = %q, %q, %q, want %q and none above", manifests[2].Key, manifests[3].Key, manifests[4].Key, before[2].Key)
	}

	manifests, err = layerkey.Wanted(top, d, modules, fakeCoder{err: layerkey.ErrUnknownCode})
	if !errors.Is(err, layerkey.ErrUnknownCode) || errors.Is(err, layerkey.ErrNoStagedCopy) {
		t.Errorf("Wanted with unknown code and a refusal = %v, want ErrUnknownCode", err)
	}

	for _, m := range manifests {
		if m.Key != "" {
			t.Errorf("%s's key with unknown code and a refusal = %q, want none", m.Layer, m.Key)
		}
	}
}

func TestKeyTakesACommand(t *testing.T) {
	layerkey.SetPackageOf(t, byName)

	script := filepath.Join(t.TempDir(), "remove.sh")
	write := func(text string) {
		err := os.WriteFile(script, []byte(text), 0o700)
		if err != nil {
			t.Fatal(err)
		}
	}

	removed := func(path string) (layer.Layer, []module.Module) {
		remove := op.New(op.Spec[args]{Name: "remove", Command: path})
		modules := []module.Module{mod{name: "m", ops: []op.Definition{remove}}}

		return layer.New("removed", layer.Installed, remove.With(args{})), modules
	}

	// The command's path is absolute, so Dir changes nothing.
	d := data()
	d.Dir = t.TempDir()

	write("#!/bin/sh\nexit 0\n")

	l, modules := removed(script)
	before := wanted(t, l, d, modules, fakeCoder{})[2]

	want := []string{"the arguments of m.remove", "command " + script, "the section of module m", "package example.test/m"}
	if !slices.Equal(names(before), want) {
		t.Errorf("removed's inputs = %q, want %q", names(before), want)
	}

	write("#!/bin/sh\nexit 2\n")

	after := wanted(t, l, d, modules, fakeCoder{})[2]
	if after.Key == before.Key {
		t.Errorf("removed's key after an edit to its command = %s, want another", after.Key)
	}

	diff := layerkey.Diff(before, after)
	if !slices.Equal(diff, []string{"command " + script + " changed"}) {
		t.Errorf("Diff after an edit to the command = %q, want command %s changed", diff, script)
	}

	missing := filepath.Join(filepath.Dir(script), "nope.sh")
	l, modules = removed(missing)

	_, err := layerkey.Wanted(l, data(), modules, fakeCoder{})
	if err == nil || !strings.Contains(err.Error(), missing) {
		t.Errorf("Wanted with a command that doesn't exist = %v, want an error naming %s", err, missing)
	}
}

func TestWantedReadsACommandFromItsDirectory(t *testing.T) {
	layerkey.SetPackageOf(t, byName)

	const command = "scripts/do.sh"

	dir := t.TempDir()

	err := os.Mkdir(filepath.Join(dir, "scripts"), 0o755)
	if err != nil {
		t.Fatal(err)
	}

	err = os.WriteFile(filepath.Join(dir, command), []byte("#!/bin/sh\nexit 0\n"), 0o700)
	if err != nil {
		t.Fatal(err)
	}

	do := op.New(op.Spec[args]{Name: "do", Command: command})
	modules := []module.Module{mod{name: "m", ops: []op.Definition{do}}}
	l := layer.New("did", layer.Installed, do.With(args{}))

	d := data()
	d.Dir = dir

	got := names(wanted(t, l, d, modules, fakeCoder{})[2])
	if !slices.Contains(got, "command "+command) {
		t.Errorf("did's inputs = %q, want command %s in them", got, command)
	}

	_, err = layerkey.Wanted(l, data(), modules, fakeCoder{})
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Wanted without the command's directory = %v, want ErrNotExist", err)
	}
}

// script writes an executable of that text at path in a new directory, which it is.
func script(t *testing.T, path, text string) string {
	t.Helper()

	dir := t.TempDir()

	err := os.MkdirAll(filepath.Dir(filepath.Join(dir, path)), 0o750)
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, path), []byte(text), 0o700)
	}

	if err != nil {
		t.Fatal(err)
	}

	return dir
}

// booted is clustered built by the bootstrap of a module cluster, which has the operations ops, by name. Each is carried out by its command in commands, or plans nothing without one.
func booted(commands map[string]string) (l layer.Layer, modules []module.Module, ops map[string]op.Definition) {
	intents, m := map[string]op.Intent{}, mod{name: "cluster"}
	ops = map[string]op.Definition{}

	for _, name := range []string{"bootstrap", "join", "poweroff", "poweron"} {
		o := operation(name)
		if commands[name] != "" {
			o = op.New(op.Spec[args]{Name: name, Command: commands[name]})
		}

		intents[name], ops[name], m.ops = o.With(args{}), o, append(m.ops, o)
	}

	modules = []module.Module{power{mod: m, off: intents["poweroff"], on: intents["poweron"]}}

	return layer.New("clustered", layer.Installed, intents["bootstrap"]), modules, ops
}

func TestKeyWithoutABindingIsPinned(t *testing.T) {
	layerkey.SetPackageOf(t, byName)

	const command = "scripts/boot.sh"

	l, modules, _ := booted(map[string]string{"bootstrap": command})
	d := layerkey.Data{Topology: fake.Topology(t, "name: lab\nnodes: [{name: node-1}]\n"), Release: "202612010000", Dir: script(t, command, "#!/bin/sh\n")}
	got := wanted(t, l, d, modules, fakeCoder{})[2]

	// Another key than this one builds every environment's layers again.
	const want = "33928559f5d8877dfa089fd6f7d9a90b29a433f7464f5c4862edac28198a74fe"
	if got.Key != want {
		t.Errorf("clustered's key = %s of the inputs %q, want %s", got.Key, names(got), want)
	}
}

func TestKeyTakesABoundCommand(t *testing.T) {
	layerkey.SetPackageOf(t, byName)

	const path = "scripts/x.sh"

	l, modules, ops := booted(nil)
	unbound := wanted(t, l, data(), modules, fakeCoder{})[2]

	// boundTo is clustered with a command of that text bound to the operation, from a directory of its own.
	boundTo := func(operation, text string) layerkey.Manifest {
		d := data()
		d.Bound = map[op.Definition]string{ops[operation]: filepath.Join(script(t, path, text), path)}

		return wanted(t, l, d, modules, fakeCoder{})[2]
	}

	for _, name := range []string{"bootstrap", "poweroff", "poweron"} {
		first, again, edited := boundTo(name, "one"), boundTo(name, "one"), boundTo(name, "two")
		input := "the command bound to cluster." + name

		want := []string{"the arguments of cluster.bootstrap", input, "package example.test/cluster"}
		if !slices.Equal(names(first), want) {
			t.Errorf("clustered's inputs with a command bound to %s = %q, want %q", name, names(first), want)
		}

		if first.Key == unbound.Key || again.Key != first.Key || edited.Key == first.Key {
			t.Errorf("clustered's key = %s, with a command bound to %s %s, from another directory %s, with an edit of it %s, want three keys, the directory changing none",
				unbound.Key, name, first.Key, again.Key, edited.Key)
		}

		diff := layerkey.Diff(first, unbound)
		if !slices.Equal(diff, []string{input + " is gone"}) {
			t.Errorf("Diff of a layer built with a command bound to %s and one built with none = %q, want the command named", name, diff)
		}
	}

	join := boundTo("join", "one")
	if join.Key != unbound.Key {
		t.Errorf("clustered's key with a command bound to an operation its build doesn't run = %s, want %s as without one", join.Key, unbound.Key)
	}
}

func TestKeyTakesAPowerOperationsOwnCommand(t *testing.T) {
	layerkey.SetPackageOf(t, byName)

	const path = "scripts/on.sh"

	l, modules, ops := booted(map[string]string{"poweron": path})
	d := data()

	keyOf := func(want ...string) string {
		t.Helper()

		m := wanted(t, l, d, modules, fakeCoder{})[2]

		want = slices.Concat([]string{"the arguments of cluster.bootstrap"}, want, []string{"package example.test/cluster"})
		if !slices.Equal(names(m), want) {
			t.Errorf("clustered's inputs = %q, want %q", names(m), want)
		}

		return m.Key
	}

	d.Dir = script(t, path, "one")
	own := keyOf("command " + path)

	d.Dir = script(t, path, "two")
	edited := keyOf("command " + path)

	if edited == own {
		t.Errorf("clustered's key after an edit to poweron's command = %s, want another", edited)
	}

	// A bound command replaces the spec's, whose file nothing reads.
	d.Dir, d.Bound = t.TempDir(), map[op.Definition]string{ops["poweron"]: filepath.Join(d.Dir, path)}
	keyOf("the command bound to cluster.poweron")
}

func TestKeyTakesAPowerOperationThatIsAnIntentOnce(t *testing.T) {
	const path = "scripts/on.sh"

	_, modules, _ := booted(map[string]string{"poweron": path})
	l := layer.New("on", layer.Installed, modules[0].(power).on)

	d := data()
	d.Dir = script(t, path, "one")

	got := slices.DeleteFunc(names(wanted(t, l, d, modules, fakeCoder{})[2]), func(name string) bool { return name != "command "+path })
	if len(got) != 1 {
		t.Errorf("the command of a power-on that is an intent too is %d inputs, want one", len(got))
	}
}

func TestKeyOfAMissingBoundCommand(t *testing.T) {
	l, modules, ops := booted(nil)
	missing := filepath.Join(t.TempDir(), "off.sh")

	d := data()
	d.Bound = map[op.Definition]string{ops["poweroff"]: missing}

	_, err := layerkey.Wanted(l, d, modules, fakeCoder{})

	want := "layer clustered: the command bound to cluster.poweroff: open " + missing + ": no such file or directory"
	if err == nil || err.Error() != want {
		t.Errorf("Wanted with a bound command that isn't there = %v, want %s", err, want)
	}
}

func TestNamedManifest(t *testing.T) {
	m := layerkey.NamedManifest("broken", layerkey.Manifest{Layer: "clustered", Key: "c1", Release: "202612010000"}, nil)
	if m.Layer != "broken" || m.Below != "clustered" || m.BelowKey != "c1" || m.Key == "" || m.Release != "202612010000" {
		t.Errorf("NamedManifest(broken, clustered c1) = %s on %s %s, key %q, release %q, want broken on clustered c1 with a key and its release", m.Layer, m.Below, m.BelowKey, m.Key, m.Release)
	}

	other := layerkey.NamedManifest("broken", layerkey.Manifest{Layer: "clustered", Key: "c2"}, nil)
	if other.Key == m.Key {
		t.Errorf("NamedManifest(broken) on c1 and on c2 have the same key %s", m.Key)
	}
}

func TestNamedManifestTakesItsCode(t *testing.T) {
	below := layerkey.Manifest{Layer: "clustered", Key: "k"}
	a := []layerkey.Input{{Name: "a", Hash: "a1"}}

	none := layerkey.NamedManifest("mine", below, nil)
	coded := layerkey.NamedManifest("mine", below, a)
	again := layerkey.NamedManifest("mine", below, a)

	if none.Key == coded.Key || coded.Key != again.Key {
		t.Errorf("NamedManifest(mine) keys: no code %s, code a %s, code a again %s, want no code apart and code a the same twice", none.Key, coded.Key, again.Key)
	}

	diff := layerkey.Diff(none, coded)
	if !slices.Equal(diff, []string{"it was taken with virga env snapshot create, which keys no test's code"}) {
		t.Errorf("Diff(no code, code a) = %q, want that virga env snapshot create took it", diff)
	}
}

func TestDiff(t *testing.T) {
	args := layerkey.Input{Name: "the arguments of cluster.bootstrap", Hash: "a0"}
	code := layerkey.Input{Name: "package hosaka.cc/virga/cluster", Hash: "c0"}
	stored := layerkey.Manifest{Layer: "clustered", Key: "k0", Below: "installed", BelowKey: "i0", Inputs: []layerkey.Input{args, code}}

	with := func(belowKey string, inputs ...layerkey.Input) layerkey.Manifest {
		return layerkey.Manifest{Layer: "clustered", Key: "k1", Below: "installed", BelowKey: belowKey, Inputs: inputs}
	}

	for _, tc := range []struct {
		name   string
		wanted layerkey.Manifest
		want   []string
	}{
		{"a hash differs", with("i0", args, layerkey.Input{Name: code.Name, Hash: "c1"}), []string{"package hosaka.cc/virga/cluster changed"}},
		{"a new input", with("i0", args, code, layerkey.Input{Name: "package hosaka.cc/virga/linstor", Hash: "l0"}), []string{"package hosaka.cc/virga/linstor is new"}},
		{"an input gone", with("i0", args), []string{"package hosaka.cc/virga/cluster is gone"}},
		{"another key below", with("i1", args, code), []string{"the layer below changed"}},
		{"the same", stored, nil},
	} {
		got := layerkey.Diff(stored, tc.wanted)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: Diff = %q, want %q", tc.name, got, tc.want)
		}
	}

	file := layerkey.Input{Name: "file main.tf", Hash: "f0"}

	edited := layerkey.Diff(with("i0", file), with("i0", layerkey.Input{Name: file.Name, Hash: "f1"}))
	if !slices.Equal(edited, []string{"file main.tf changed"}) {
		t.Errorf("Diff of an edited file = %q, want file main.tf changed", edited)
	}

	twice := with("i0", args, layerkey.Input{Name: args.Name, Hash: "a1"})

	got := layerkey.Diff(twice, twice)
	if got != nil {
		t.Errorf("Diff of two intents of one operation with itself = %q, want nothing", got)
	}
}

func TestExplain(t *testing.T) {
	l, modules := clustered("local")
	current := wanted(t, l, data(), modules, fakeCoder{})

	d := data()
	d.Release = "202612020000"
	old := wanted(t, l, d, modules, fakeCoder{})

	storedOf := func(manifests []layerkey.Manifest) func(string) (layerkey.Manifest, bool) {
		return func(name string) (layerkey.Manifest, bool) {
			i := slices.IndexFunc(manifests, func(m layerkey.Manifest) bool { return m.Layer == name })
			if i < 0 {
				return layerkey.Manifest{}, false
			}

			return manifests[i], true
		}
	}

	got := layerkey.Explain(current, storedOf(old))
	want := []string{"the release changed"}

	if !slices.Equal(got, want) {
		t.Errorf("Explain(another release) = %q, want %q", got, want)
	}

	got = layerkey.Explain(current, storedOf(old[:2]))
	want = []string{"the release changed", "layer clustered was never built"}

	if !slices.Equal(got, want) {
		t.Errorf("Explain(another release, no clustered) = %q, want %q", got, want)
	}
}
