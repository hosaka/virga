package layer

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

	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/seam"
	"hosaka.cc/virga/topology"
)

// Input is one thing a layer's key is made of, with its own hash.
type Input struct {
	Name string `json:"name"` // "the release", "package hosaka.cc/virga/cluster"
	Hash string `json:"hash"`
}

// Manifest is a layer's key with every input that made it, and what the modules kept when its snapshot was taken.
type Manifest struct {
	Layer    string                     `json:"layer"`
	Key      string                     `json:"key"`
	Below    string                     `json:"below,omitempty"` // "" for empty
	BelowKey string                     `json:"below_key,omitempty"`
	Release  string                     `json:"release,omitempty"` // the release it was built on, "" for empty
	Inputs   []Input                    `json:"inputs"`
	Kept     map[string]json.RawMessage `json:"kept,omitempty"`
	Taken    time.Time                  `json:"taken"`
}

// argumentsOf and an operation's name make the name of the input that is the operation's arguments.
const argumentsOf = "the arguments of "

// boundTo and an operation's name make the name of the input that is the command bound to the operation.
const boundTo = "the command bound to "

// Built reports whether m is of a layer a setup declares and intents build, not the engine's or a named one.
func (m Manifest) Built() bool {
	return slices.ContainsFunc(m.Inputs, func(in Input) bool { return strings.HasPrefix(in.Name, argumentsOf) })
}

// TakenByHand reports whether m is of a named layer that virga env snapshot create took, the only one with no input.
func (m Manifest) TakenByHand() bool {
	return len(m.Inputs) == 0
}

// Data is what an environment's layers read.
type Data struct {
	Topology *topology.Topology
	Release  string
	Host     any    // the host settings, hashed as their JSON
	Dir      string // where a command's relative path is from, "" for the working directory

	Bound map[op.Definition]string // the file of the command bound to an operation, which carries it out in place of its spec

	// Staged is the inputs of the staged copy and the roots of the code that builds it, nil for a setup without a seam.
	Staged func() (inputs []Input, roots []string, err error)
}

// Coder hashes the code that builds a layer. *Hasher is the one a binary uses.
type Coder interface {
	// Code is, for each list of roots in order, one input per thing those packages and everything they import are made of. No two of the lists it gives share a backing array.
	Code(roots [][]string) ([][]Input, error)
}

// ErrUnknownCode means the binary can't tell what code it was built from.
var ErrUnknownCode = errors.New("this virga can't tell what code it was built from")

// ErrNoStagedCopy means the repository can't be staged: Wanted returns it with the manifests, Key "" from the first layer that takes the copy up, and their Inputs, lacking its files, aren't to be compared.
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

// Wanted is the manifest of each layer of l's chain as this binary and d give it, Empty's first, with Kept and Taken unset and d's release on every layer above Empty. When code fails with ErrUnknownCode every Key is "" and the error is returned with the manifests. For a d.Staged that fails see ErrNoStagedCopy.
func Wanted(l Layer, d Data, modules []module.Module, code Coder) ([]Manifest, error) {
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
		inputs, of, err := c.data(d, modules)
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

// data is the inputs of what l reads and the roots of the code that builds it. With ErrNoStagedCopy they are those without the staged copy's.
func (l Layer) data(d Data, modules []module.Module) ([]Input, []string, error) {
	switch l {
	case Empty:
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

		return []Input{hashed("the topology", topo), hashed("the host settings", host)}, []string{"hosaka.cc/virga/env"}, nil
	case Installed:
		seeded := map[string][]string{}
		for _, n := range d.Topology.Nodes {
			seeded[n.Name] = module.SeedsOf(modules, d.Topology, n.Name).Applications
		}

		applications, err := json.Marshal(seeded)
		if err != nil {
			return nil, nil, fmt.Errorf("the modules' applications: %w", err)
		}

		return []Input{hashed("the release", []byte(d.Release)), hashed("the modules' applications", applications)}, []string{"hosaka.cc/virga/install"}, nil
	}

	var inputs []Input

	for _, i := range l.d.intents {
		name, command, err := d.Command(modules, i.Definition())
		if err != nil {
			return nil, nil, err
		}

		inputs = append(inputs, hashed(argumentsOf+name, i.JSON()))
		inputs = append(inputs, command...)
	}

	for _, o := range l.powerOperations(modules) {
		_, command, err := d.Command(modules, o)
		if err != nil {
			return nil, nil, err
		}

		inputs = append(inputs, command...)
	}

	var roots []string

	builders := l.builders(modules)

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

	user := slices.IndexFunc(builders, func(m module.Module) bool { return seam.IsUser(m) })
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

// Command is the name of the operation o, "<module>.<operation>", and the input that is the command bound to it, else its spec's own, none when its plan carries it out.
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
func (l Layer) powerOperations(modules []module.Module) []op.Definition {
	p, ok := op.PowerOf(modules)
	if !ok {
		return nil
	}

	defs := []op.Definition{p.PowerOff().Definition(), p.PowerOn().Definition()}

	return slices.DeleteFunc(defs, func(d op.Definition) bool {
		return slices.ContainsFunc(l.d.intents, func(i op.Intent) bool { return i.Definition() == d })
	})
}

// builders are the modules, in module order, that own or take part in one of l's intents or the power operations a build runs.
func (l Layer) builders(modules []module.Module) []module.Module {
	defs := l.powerOperations(modules)
	for _, i := range l.d.intents {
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

// NamedManifest is the manifest of a named layer on below: its key is of its name, below's key and code, and its release is below's. One the command line takes has no code.
func NamedManifest(name string, below Manifest, code []Input) Manifest {
	inputs := append([]Input{}, code...)
	slices.SortFunc(inputs, func(a, b Input) int { return cmp.Compare(a.Name, b.Name) })

	return Manifest{Layer: name, Key: key(name, below.Key, inputs), Below: below.Layer, BelowKey: below.Key, Release: below.Release, Inputs: inputs}
}

// Diff is what differs between a stored manifest and the wanted one of the same layer, one phrase per input, or one alone when the stored has no input to compare.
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

// Explain is what changed since the chain's snapshots were taken: Diff of each layer of wanted against the manifest stored gives for it, the lowest layer first, each phrase once.
func Explain(wanted []Manifest, stored func(layer string) (Manifest, bool)) []string {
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
