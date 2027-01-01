// Package layerkey computes and compares the keys of layers. A layer is the
// saved state of an environment at one point of its build, and package layer
// declares it.
//
// Each layer has a key. The key is a hash of everything that the layer is built
// from: the key of the layer below it, the data that the layer reads and the
// code that builds it. A saved layer is current while Virga computes the same
// key for it, and stale after that.
//
// [Wanted] returns a [Manifest] for each layer, which has the key and every
// [Input] that made it. [Diff] and [Explain] say what changed since Virga took
// a snapshot. [Hasher] hashes the Go code.
package layerkey

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"hosaka.cc/virga/internal/seed"
	"hosaka.cc/virga/internal/stagedcopy"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/topology"
)

// Input is one of the things that the key of a layer is made of: a name that
// says what the thing is, and a hash of its content. Virga compares the inputs
// of a saved layer with the inputs of now, and so it can say what changed.
type Input struct {
	// Name says what the input is, in words that Virga prints, such as "the
	// release", "package hosaka.cc/virga/cluster" or "file main.tf".
	Name string `json:"name"`

	// Hash is a string that changes when the content of the input changes.
	// It is usually a SHA-256 hash in hexadecimal. The Go version and a
	// released Go module have other forms, so compare a Hash and don't read
	// it.
	Hash string `json:"hash"`
}

// Manifest is the key of one layer with every input that made the key. [Wanted]
// computes the manifest that a layer has now. When Virga takes the snapshot of
// a layer, it stores the manifest with the snapshot as JSON, together with the
// name of the nodes' interface and what the modules kept at that moment.
//
// A stored manifest whose Key is the Key of the manifest of now belongs to a
// current layer.
type Manifest struct {
	// Layer is the name of the layer.
	Layer string `json:"layer"`

	// Key is the key of the layer, a SHA-256 hash in hexadecimal. It is the
	// hash of Layer, of BelowKey and of the name and the hash of each of
	// Inputs, in their order. It is "" in a manifest from Wanted when Virga
	// can't compute the key.
	Key string `json:"key"`

	// Below is the name of the layer below. It is "" for the layer empty.
	Below string `json:"below,omitempty"`

	// BelowKey is the Key of the layer below. It is "" for the layer empty.
	BelowKey string `json:"below_key,omitempty"`

	// Release is the version of the IncusOS release that the layer was
	// built on. It is "" for the layer empty.
	Release string `json:"release,omitempty"`

	// Interface is the name of the network interface that the nodes had
	// when Virga took the snapshot. When Virga goes back to the layer, the
	// environment gets this name back. It is "" in a manifest that has no
	// snapshot yet and for the layer empty. An earlier version of Virga
	// didn't record it, so it is also "" in a manifest from that version.
	// Virga then takes it for seed.DefaultInterface.
	Interface string `json:"interface,omitempty"`

	// Inputs are the things that the key is made of, beside the layer's
	// name and BelowKey.
	Inputs []Input `json:"inputs"`

	// Kept has the document that each module kept about the environment
	// when Virga took the snapshot, by the name of the module. When Virga
	// goes back to the layer, the modules get these documents back. Kept is
	// nil in a manifest that has no snapshot yet.
	Kept map[string]json.RawMessage `json:"kept,omitempty"`

	// Taken is the time at which Virga took the snapshot, in UTC. It is the
	// zero time in a manifest that has no snapshot yet.
	Taken time.Time `json:"taken"`
}

// argumentsOf and an operation's name make the name of the input that is the operation's arguments.
const argumentsOf = "the arguments of "

// boundTo and an operation's name make the name of the input that is the command bound to the operation.
const boundTo = "the command bound to "

// Built reports whether m is the manifest of a layer that a setup declares with
// [layer.New]. It reports false for the manifest of [layer.Empty], of
// [layer.Installed] and of a named layer.
func (m Manifest) Built() bool {
	return slices.ContainsFunc(m.Inputs, func(in Input) bool { return strings.HasPrefix(in.Name, argumentsOf) })
}

// TakenByHand reports whether m is the manifest of a named layer that the
// command virga env snapshot create saved. Only such a manifest has no input,
// because the command has no test whose code it can hash.
func (m Manifest) TakenByHand() bool {
	return len(m.Inputs) == 0
}

// Data is what the layers of one environment read, beside their code. Virga
// fills it in and gives it to [Wanted], which makes the inputs of each layer
// from it.
type Data struct {
	// Topology is the topology of the environment. Wanted returns an error
	// when it is nil.
	Topology *topology.Topology

	// Release is the version of the IncusOS release that the environment
	// has.
	Release string

	// Host is the settings that the environment has on its Incus server,
	// such as the storage pool of the machines. Wanted hashes the JSON of
	// the value.
	Host any

	// Dir is the directory that the relative path of an operation's
	// external command starts from. If it is "", the path starts from the
	// working directory.
	Dir string

	// Bound has the path of the command that is bound to an operation, by
	// the operation. A bound command carries out the operation in place of
	// the operation's own plan or command.
	Bound map[op.Definition]string

	// Staged returns the inputs of the staged copy, which is the copy of
	// the repository that Virga runs OpenTofu on in a test. It also returns
	// the import paths of the packages whose code writes files into the
	// copy. Staged is nil for a setup without a seam manifest.
	//
	// Wanted calls Staged once at most, and only when a module of one of
	// the layers works on the staged copy.
	Staged func() (inputs []Input, roots []string, err error)
}

// Coder hashes the Go code that builds a layer. Virga uses a [Hasher], and a
// test can give [Wanted] a Coder of its own.
type Coder interface {
	// Code returns the inputs of the Go code of several layers. Each
	// element of roots has the import paths of the packages that build one
	// layer. The result has one list of inputs for each element of roots,
	// in the same order. A list has the inputs of those packages and of
	// every package that they import.
	//
	// Wanted sorts each list and appends to it, so no two lists of the
	// result can share an array.
	//
	// If the binary can't tell what code it was built from, Code returns an
	// error that wraps ErrUnknownCode.
	Code(roots [][]string) ([][]Input, error)
}

// ErrUnknownCode is the error of a binary that can't tell what Go code it was
// built from, so Virga can't compute the key of a layer. [Hasher.Code] and
// [Hasher.Tests] return an error that wraps it and says why. An example is a
// development build that runs outside the directory of its source code.
//
// [Wanted] returns it together with the manifests. No manifest has a Key then,
// and the Inputs have no code.
var ErrUnknownCode = errors.New("this virga can't tell what code it was built from")

// ErrNoStagedCopy is the error of [Wanted] when Virga can't make the staged
// copy of the repository, for example because the repository is not a git
// checkout. The staged copy is the copy that Virga runs OpenTofu on in a test.
//
// Wanted returns it together with the manifests. The first layer that needs the
// staged copy has no Key then, and neither has any layer above it. The Inputs
// of a layer that needs the copy lack the files of the copy, so don't compare
// them with the Inputs of a stored manifest.
var ErrNoStagedCopy = errors.New("Virga can't make a copy of the repository")

// belowChanged is what Diff says of a layer whose own inputs are the same and whose key below isn't.
const belowChanged = "the layer below changed"

// takenWithoutCode is what Diff says of a named layer the command line took, when the wanted one has a test's code.
const takenWithoutCode = "it was taken with virga env snapshot create, which keys no test's code"

// packageOf is the import path of the package that declares m's type.
var packageOf = func(m module.Module) string {
	t := reflect.TypeOf(m)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	return t.PkgPath()
}

// Wanted returns the manifest that l and every layer below it have now, in the
// order of [layer.Layer.Chain]: the manifest of [layer.Empty] first and the
// manifest of l last. Virga compares these manifests with the stored ones to
// find the saved layers that are current.
//
// d is the data of the environment, modules are the modules of the setup, and
// code hashes the Go code. Wanted reads files of the repository and can run go
// and git, but it doesn't reach the environment and it changes nothing. The
// manifests have no Interface, no Kept and no Taken, and every layer above Empty
// has the Release of d.
//
// In two cases Wanted returns the manifests together with an error, and some of
// them have no Key. One is an error that wraps [ErrUnknownCode], and the other
// is one that wraps [ErrNoStagedCopy]. With any other error Wanted returns no
// manifest. Examples are a d without a topology, an operation that no module
// owns, and a command whose file can't be read.
func Wanted(l layer.Layer, d Data, modules []module.Module, code Coder) ([]Manifest, error) {
	if d.Topology == nil {
		return nil, errors.New("the layers' data has no topology")
	}

	if d.Staged != nil {
		d.Staged = once(d.Staged)
	}

	chain := l.Chain()
	manifests := make([]Manifest, len(chain))
	roots := make([][]string, len(chain))
	keyed := len(chain) // how many layers, from Empty, have a key

	var unstaged error

	for i, c := range chain {
		inputs, of, err := data(c, d, modules)
		switch {
		case err != nil && !errors.Is(err, ErrNoStagedCopy):
			return nil, fmt.Errorf("layer %s: %w", c.Name(), err)
		case err != nil && unstaged == nil:
			keyed, unstaged = i, fmt.Errorf("layer %s: %w", c.Name(), err)
		}

		manifests[i], roots[i] = Manifest{Layer: c.Name(), Inputs: inputs}, of
		if i > 0 {
			manifests[i].Below, manifests[i].Release = chain[i-1].Name(), d.Release
		}
	}

	codes, err := code.Code(roots)

	switch {
	case errors.Is(err, ErrUnknownCode):
		return manifests, err
	case err != nil:
		return nil, err
	}

	for i := range manifests {
		m := &manifests[i]

		slices.SortFunc(codes[i], func(a, b Input) int { return cmp.Compare(a.Name, b.Name) })
		m.Inputs = append(m.Inputs, codes[i]...)

		if i > 0 {
			m.BelowKey = manifests[i-1].Key
		}

		if i < keyed {
			m.Key = key(m.Layer, m.BelowKey, m.Inputs)
		}
	}

	return manifests, unstaged
}

// once is staged, asked at most once.
func once(staged func() ([]Input, []string, error)) func() ([]Input, []string, error) {
	var (
		inputs []Input
		roots  []string
		err    error
	)

	ask := sync.OnceFunc(func() { inputs, roots, err = staged() })

	return func() ([]Input, []string, error) {
		ask()

		return inputs, roots, err
	}
}

// installed is data of [layer.Installed]. It has the interface's name only if that isn't the default one.
func installed(d Data, modules []module.Module) ([]Input, []string, error) {
	applications := map[string][]string{}
	interfaces := map[string]string{}

	for _, n := range d.Topology.Nodes {
		seeds := module.SeedsOf(modules, d.Topology, n.Name)

		name, err := seed.Interface(n.Name, seeds.Interfaces)
		if err != nil {
			return nil, nil, err
		}

		applications[n.Name], interfaces[n.Name] = seeds.Applications, name
	}

	shared, err := seed.SharedInterface(d.Topology.Nodes, interfaces)
	if err != nil {
		return nil, nil, err
	}

	seeded, err := json.Marshal(applications)
	if err != nil {
		return nil, nil, fmt.Errorf("the modules' applications: %w", err)
	}

	inputs := []Input{hashed("the release", []byte(d.Release)), hashed("the modules' applications", seeded)}

	if shared != seed.DefaultInterface {
		named, err := json.Marshal(interfaces)
		if err != nil {
			return nil, nil, fmt.Errorf("the interface: %w", err)
		}

		inputs = append(inputs, hashed("the interface", named))
	}

	return inputs, []string{"hosaka.cc/virga/internal/install"}, nil
}

// data is the inputs of what l reads and the roots of the code that builds it. With ErrNoStagedCopy they are those without the staged copy's.
func data(l layer.Layer, d Data, modules []module.Module) ([]Input, []string, error) {
	switch l {
	case layer.Empty:
		t := *d.Topology
		t.Release, t.Modules = "", nil

		topo, err := t.YAML()
		if err != nil {
			return nil, nil, fmt.Errorf("the topology: %w", err)
		}

		host, err := json.Marshal(d.Host)
		if err != nil {
			return nil, nil, fmt.Errorf("the host settings: %w", err)
		}

		return []Input{hashed("the topology", topo), hashed("the host settings", host)}, []string{"hosaka.cc/virga/internal/env"}, nil
	case layer.Installed:
		return installed(d, modules)
	}

	var inputs []Input

	for _, i := range l.Intents() {
		name, command, err := d.Command(modules, i.Definition())
		if err != nil {
			return nil, nil, err
		}

		inputs = append(inputs, hashed(argumentsOf+name, i.JSON()))
		inputs = append(inputs, command...)
	}

	for _, o := range powerOperations(l, modules) {
		_, command, err := d.Command(modules, o)
		if err != nil {
			return nil, nil, err
		}

		inputs = append(inputs, command...)
	}

	var roots []string

	builders := builders(l, modules)

	for _, m := range builders {
		section, ok := d.Topology.Modules[m.Name()]
		if ok {
			doc, err := json.Marshal(section)
			if err != nil {
				return nil, nil, fmt.Errorf("the section of module %s: %w", m.Name(), err)
			}

			inputs = append(inputs, hashed("the section of module "+m.Name(), doc))
		}

		root := packageOf(m)
		if !slices.Contains(roots, root) {
			roots = append(roots, root)
		}
	}

	user := slices.IndexFunc(builders, func(m module.Module) bool { return stagedcopy.IsUser(m) })
	if user < 0 {
		return inputs, roots, nil
	}

	if d.Staged == nil {
		return nil, nil, fmt.Errorf("module %s works on a copy of the repository, and the setup doesn't describe that copy. Set Seam in virga/main.go", builders[user].Name())
	}

	files, of, err := d.Staged()

	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		// The caller gave up, which says nothing of the repository.
		return nil, nil, err
	case err != nil:
		return inputs, roots, fmt.Errorf("%w: %w", ErrNoStagedCopy, err)
	}

	for _, root := range of {
		if !slices.Contains(roots, root) {
			roots = append(roots, root)
		}
	}

	sorted := slices.SortedFunc(slices.Values(files), func(a, b Input) int { return cmp.Compare(a.Name, b.Name) })

	return append(inputs, sorted...), roots, nil
}

// Command returns the name of the operation o in the form
// "<module>.<operation>", and the input of the command that carries o out. If
// d.Bound has a command for o, the input is the hash of that file. Otherwise it
// is the hash of the file of o's own external command, whose relative path
// starts from d.Dir. If o has neither, its plan carries it out, and inputs is
// empty.
//
// Command returns an error when no module of modules owns o, and when it can't
// read the file of the command.
func (d Data) Command(modules []module.Module, o op.Definition) (name string, inputs []Input, err error) {
	_, name, ok := op.OwnerOf(modules, o)
	if !ok {
		return "", nil, fmt.Errorf("no module owns its operation %s", o.Name())
	}

	input, what := "command "+o.Command(), "the command of "+name
	file, bound := d.Bound[o]

	switch {
	case bound:
		input, what = boundTo+name, boundTo+name
	case o.Command() == "":
		return name, nil, nil
	case d.Dir == "" || filepath.IsAbs(o.Command()):
		file = o.Command()
	default:
		file = filepath.Join(d.Dir, o.Command())
	}

	executable, err := os.ReadFile(file)
	if err != nil {
		return "", nil, fmt.Errorf("%s: %w", what, err)
	}

	return name, []Input{hashed(input, executable)}, nil
}

// powerOperations are the power operations a build of l runs that none of its intents is of.
func powerOperations(l layer.Layer, modules []module.Module) []op.Definition {
	p, ok := op.PowerOf(modules)
	if !ok {
		return nil
	}

	defs := []op.Definition{p.PowerOff().Definition(), p.PowerOn().Definition()}

	return slices.DeleteFunc(defs, func(d op.Definition) bool {
		return slices.ContainsFunc(l.Intents(), func(i op.Intent) bool { return i.Definition() == d })
	})
}

// builders are the modules, in module order, that own or take part in one of l's intents or the power operations a build runs.
func builders(l layer.Layer, modules []module.Module) []module.Module {
	defs := powerOperations(l, modules)
	for _, i := range l.Intents() {
		defs = append(defs, i.Definition())
	}

	builds := map[string]bool{}

	for _, d := range defs {
		for _, m := range op.Working(modules, d) {
			builds[m.Name()] = true
		}
	}

	return slices.DeleteFunc(slices.Clone(modules), func(m module.Module) bool { return !builds[m.Name()] })
}

// NamedManifest returns the manifest of the named layer name, which a test or
// the command virga env snapshot create saves on the layer of below. code has
// the inputs of the test binary, from [Hasher.Tests]. It is nil for the
// command, which has no test.
//
// The key is made of name, of the Key of below and of code. The manifest has
// the Release of below, the inputs of code sorted by name, and no Interface, no
// Kept and no Taken. NamedManifest doesn't change code.
func NamedManifest(name string, below Manifest, code []Input) Manifest {
	inputs := append([]Input{}, code...)
	slices.SortFunc(inputs, func(a, b Input) int { return cmp.Compare(a.Name, b.Name) })

	return Manifest{Layer: name, Key: key(name, below.Key, inputs), Below: below.Layer, BelowKey: below.Key, Release: below.Release, Inputs: inputs}
}

// Diff returns what differs between stored, which is the manifest of a saved
// layer, and wanted, which is the manifest that the same layer has now. The
// result has one phrase for each input that differs, in words that Virga
// prints: "the release changed", "file main.tf is new" or "package
// example.org/x is gone". It is empty when nothing differs.
//
// There are two results of one phrase. If the inputs are the same and only
// BelowKey differs, the phrase is "the layer below changed". If stored is
// [Manifest.TakenByHand] and wanted has inputs, the phrase says that the
// command virga env snapshot create saved the layer without the code of a test.
func Diff(stored, wanted Manifest) []string {
	if stored.TakenByHand() && len(wanted.Inputs) > 0 {
		return []string{takenWithoutCode}
	}

	// Each stored input's hashes by name, in order. A wanted input is compared with the first left of its name.
	left := map[string][]string{}
	for _, in := range stored.Inputs {
		left[in.Name] = append(left[in.Name], in.Hash)
	}

	var phrases []string

	for _, in := range wanted.Inputs {
		hashes := left[in.Name]

		switch {
		case len(hashes) == 0:
			phrases = append(phrases, in.Name+" is new")
			continue
		case hashes[0] != in.Hash:
			phrases = append(phrases, in.Name+" changed")
		}

		left[in.Name] = hashes[1:]
	}

	for _, in := range stored.Inputs {
		hashes := left[in.Name]
		if len(hashes) > 0 {
			phrases = append(phrases, in.Name+" is gone")
			left[in.Name] = hashes[1:]
		}
	}

	if len(phrases) == 0 && stored.BelowKey != wanted.BelowKey {
		phrases = append(phrases, belowChanged)
	}

	return phrases
}

// Explain returns what changed since Virga took the snapshots of a layer and of
// the layers below it. wanted has the manifests of now, the lowest layer first,
// as [Wanted] returns them. stored returns the stored manifest of a layer by
// the name of the layer, and false when Virga has none.
//
// The result has the phrases of [Diff] for each layer of wanted in turn, each
// phrase once. For a layer without a stored manifest the phrase is "layer
// <name> was never built". The phrase "the layer below changed" is in the
// result only when no lower layer gave a phrase.
func Explain(wanted []Manifest, stored func(name string) (Manifest, bool)) []string {
	var phrases []string

	add := func(phrase string) {
		if !slices.Contains(phrases, phrase) {
			phrases = append(phrases, phrase)
		}
	}

	for _, w := range wanted {
		s, ok := stored(w.Layer)
		if !ok {
			add("layer " + w.Layer + " was never built")

			continue
		}

		for _, phrase := range Diff(s, w) {
			// A lower layer that changed already says why this one's key below did.
			if phrase != belowChanged || len(phrases) == 0 {
				add(phrase)
			}
		}
	}

	return phrases
}

// key is the hex SHA-256 of a layer's name, the key below and each input's name and hash, in order, each ended by a zero byte.
func key(name, below string, inputs []Input) string {
	fields := []string{name, below}
	for _, in := range inputs {
		fields = append(fields, in.Name, in.Hash)
	}

	var b []byte
	for _, f := range fields {
		b = append(b, f...)
		b = append(b, 0)
	}

	return hexSum(b)
}

// hashed is the input name with the hash of data.
func hashed(name string, data []byte) Input {
	return Input{Name: name, Hash: hexSum(data)}
}

func hexSum(data []byte) string {
	sum := sha256.Sum256(data)

	return hex.EncodeToString(sum[:])
}
