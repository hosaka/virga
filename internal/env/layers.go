package env

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"hosaka.cc/virga/internal/seed"
	"hosaka.cc/virga/internal/substrate"
	"hosaka.cc/virga/topology"
)

const (
	keyLayer    = "user.virga.layer"
	keyManifest = "user.virga.manifest."
)

// LayerRef names one saved layer of an environment. A layer is the saved state
// of the whole environment at one point of its build, and Virga keeps it as a
// snapshot of every machine. The zero LayerRef means no layer.
type LayerRef struct {
	// Name is the name of the layer, such as "installed".
	Name string `json:"name"`

	// Key is the key that the layer was saved with. A key is a hash of
	// everything that the layer is built from, and a saved layer whose key
	// no longer matches is stale. An environment can have saved layers with
	// the same name and different keys.
	Key string `json:"key"`
}

// SnapshotName returns the name of the snapshots that hold the layer ref, which
// is the same on every machine. It is [EmptySnapshot] for the layer of that
// name. For every other layer it is the name of the layer, a hyphen, and the
// first 12 characters of the key.
func SnapshotName(ref LayerRef) string {
	if ref.Name == EmptySnapshot {
		return EmptySnapshot
	}

	return ref.Name + "-" + ref.Key[:min(len(ref.Key), 12)]
}

// manifestKey is the project's key of a layer's manifest.
func manifestKey(ref LayerRef) string {
	return keyManifest + ref.Name + "." + ref.Key
}

// manifestRef is the layer whose manifest the key holds, false for a key that holds none.
func manifestRef(key string) (LayerRef, bool) {
	rest, ok := strings.CutPrefix(key, keyManifest)
	dot := strings.LastIndexByte(rest, '.')

	if !ok || dot <= 0 || dot == len(rest)-1 {
		return LayerRef{}, false
	}

	return LayerRef{Name: rest[:dot], Key: rest[dot+1:]}, true
}

// Snapshot takes a snapshot with the given name of every machine and its
// drives, all machines at the same time. Every machine must be stopped. If one
// runs, Snapshot changes nothing and returns an error that names the running
// nodes.
//
// Snapshot first deletes the snapshots of that name that the machines have. If
// it fails after that, some machines can be without a snapshot of the name.
//
// Snapshot records no layer. [Env.Taken] does that.
func (e *Env) Snapshot(name string) error {
	running, err := e.Running()
	if err != nil {
		return err
	}

	// Replacing a snapshot deletes it first, so a machine that runs is refused before any snapshot goes.
	if len(running) > 0 {
		return fmt.Errorf("snapshot %s needs every machine stopped, running: %s", name, strings.Join(running, ", "))
	}

	// Every machine loses the old snapshot before any takes the new, so a failure leaves the name off some machine.
	err = e.DeleteSnapshot(name)
	if err != nil {
		return err
	}

	return e.each(func(m *substrate.Machine) error { return m.Snapshot(name) })
}

// Restore stops every machine by force and brings each one back to the snapshot
// name, with its drives. It works on all machines at the same time and leaves
// them stopped. ctx ends the stops and not the restores, so a machine that is
// stopped when ctx ends is still restored. The error of Restore has the error
// of every machine that failed.
//
// Restore records nothing. [Env.Restored] does that.
func (e *Env) Restore(ctx context.Context, name string) error {
	return e.each(func(m *substrate.Machine) error {
		err := m.Stop(ctx, 0)
		if err != nil {
			return err
		}

		return m.Restore(name)
	})
}

// Snapshots returns the names of the snapshots that every machine of the
// environment has. A snapshot that one machine lacks, or one drive of a
// machine, isn't in the result.
func (e *Env) Snapshots() ([]string, error) {
	var names []string

	for i, n := range e.Topology.Nodes {
		has, err := e.Machine(n.Name).Snapshots()
		if err != nil {
			return nil, err
		}

		if i == 0 {
			names = has
		}

		names = slices.DeleteFunc(names, func(s string) bool { return !slices.Contains(has, s) })
	}

	return names, nil
}

// DeleteSnapshot deletes the snapshot name from every machine and its drives,
// on all machines at the same time. A machine that has no such snapshot is not
// an error.
func (e *Env) DeleteSnapshot(name string) error {
	return e.each(func(m *substrate.Machine) error { return m.DeleteSnapshot(name) })
}

// each runs do on every node's machine at once.
func (e *Env) each(do func(*substrate.Machine) error) error {
	errs := make([]error, len(e.Topology.Nodes))

	var wg sync.WaitGroup
	for i, n := range e.Topology.Nodes {
		wg.Go(func() { errs[i] = do(e.Machine(n.Name)) })
	}

	wg.Wait()

	return errors.Join(errs...)
}

// Manifests returns the manifest of every saved layer of the environment. The
// manifest of a layer is the JSON document that Virga stores when it takes the
// layer, a [hosaka.cc/virga/internal/layerkey.Manifest]. It says what the layer was built
// from.
//
// A manifest in the result doesn't prove that the snapshots of the layer are
// there. Compare [SnapshotName] of the layer with [Env.Snapshots] to know that.
func (e *Env) Manifests() (map[LayerRef]json.RawMessage, error) {
	keys, err := e.Project.Keys()
	if err != nil {
		return nil, err
	}

	docs := map[LayerRef]json.RawMessage{}

	for key, value := range keys {
		ref, ok := manifestRef(key)
		if ok {
			docs[ref] = json.RawMessage(value)
		}
	}

	return docs, nil
}

// SetManifest stores doc as the manifest of the layer ref. A nil or empty doc
// removes the manifest.
func (e *Env) SetManifest(ref LayerRef, doc json.RawMessage) error {
	return e.Project.SetKeys(map[string]string{manifestKey(ref): string(doc)})
}

// Layer returns the layer that the machines run from, which is the layer that
// Virga last took or went back to. It returns the zero [LayerRef] when the
// project stores none. That is the case for a new environment, and while Virga
// restores a layer.
func (e *Env) Layer() (LayerRef, error) {
	keys, err := e.Project.Keys()
	if err != nil {
		return LayerRef{}, err
	}

	var ref LayerRef

	value := keys[keyLayer]
	if value == "" {
		return ref, nil
	}

	err = json.Unmarshal([]byte(value), &ref)
	if err != nil {
		return LayerRef{}, fmt.Errorf("environment %s: %s: %w", e.Name, keyLayer, err)
	}

	return ref, nil
}

// SetLayer records ref as the layer that the machines run from. The zero ref
// removes the record, which means that the machines run from no layer.
func (e *Env) SetLayer(ref LayerRef) error {
	value, err := layerValue(ref)
	if err != nil {
		return err
	}

	return e.Project.SetKeys(map[string]string{keyLayer: value})
}

// Taken records that [Env.Snapshot] took the snapshot of the layer ref. In one
// update of the project, it stores doc as the manifest of the layer and records
// ref as the layer that the machines run from.
func (e *Env) Taken(ref LayerRef, doc json.RawMessage) error {
	value, err := layerValue(ref)
	if err != nil {
		return err
	}

	return e.Project.SetKeys(map[string]string{manifestKey(ref): string(doc), keyLayer: value})
}

// Restored records that [Env.Restore] brought the machines back to the snapshot
// of the layer ref. In one update of the project, it does all of this:
//
//   - It records ref as the layer that the machines run from.
//   - It removes the list of the lost nodes, the record that a test waits for a
//     person, and the record of the last use.
//   - It replaces the documents that the modules keep with kept, which has the
//     document of each module by the name of the module. The document of a
//     module that kept doesn't have is removed.
//   - It stores release as the release of the environment, unless release is
//     "".
//   - It stores iface as the interface's name of the environment, or
//     seed.DefaultInterface when iface is "". The layer empty has no name, and
//     neither has a layer that an earlier version of Virga took.
//   - It stores top as the topology of the environment, unless top is nil.
//
// Restored also sets the Interface of e, and its Release and its Topology when
// it stored them.
func (e *Env) Restored(ref LayerRef, kept map[string]json.RawMessage, release, iface string, top *topology.Topology) error {
	set, err := e.keptKeys(kept)
	if err != nil {
		return err
	}

	set[keyLayer], err = layerValue(ref)
	if err != nil {
		return err
	}

	set[keyLost] = ""
	set[keyContinue] = ""
	set[keyUse] = ""
	set[keyInterface] = cmp.Or(iface, seed.DefaultInterface)

	if release != "" {
		set[keyRelease] = release
	}

	if top != nil {
		data, err := top.YAML()
		if err != nil {
			return err
		}

		set[keyTopology] = string(data)
	}

	err = e.Project.SetKeys(set)
	if err != nil {
		return err
	}

	e.Release, e.Interface = cmp.Or(release, e.Release), set[keyInterface]

	if top != nil {
		e.Topology = top
	}

	return nil
}

// layerValue is ref as user.virga.layer holds it, "" for the zero ref, which Incus removes.
func layerValue(ref LayerRef) (string, error) {
	if ref == (LayerRef{}) {
		return "", nil
	}

	value, err := json.Marshal(ref)

	return string(value), err
}

// keptKeys are the keys that replace what every module keeps with docs, the documents of modules docs lacks set to "", which Incus removes.
func (e *Env) keptKeys(docs map[string]json.RawMessage) (map[string]string, error) {
	keys, err := e.Project.Keys()
	if err != nil {
		return nil, err
	}

	set := map[string]string{}

	for key := range keys {
		if strings.HasPrefix(key, keyKept) {
			set[key] = ""
		}
	}

	for name, doc := range docs {
		set[keyKept+name] = string(doc)
	}

	return set, nil
}

// SetRelease stores version as the release of the environment and sets the
// Release of e. It installs nothing. The release is the version of IncusOS that
// Virga installs on a node from then on.
func (e *Env) SetRelease(version string) error {
	err := e.Project.SetKeys(map[string]string{keyRelease: version})
	if err != nil {
		return err
	}

	e.Release = version

	return nil
}

// SetInterface stores name as the interface's name of the environment and sets
// the Interface of e. It installs nothing.
func (e *Env) SetInterface(name string) error {
	err := e.Project.SetKeys(map[string]string{keyInterface: name})
	if err != nil {
		return err
	}

	e.Interface = name

	return nil
}

// Running returns the names of the nodes whose machines run, in the order of
// the topology. It returns nil when none runs. It asks the Incus server once
// for each node.
func (e *Env) Running() ([]string, error) {
	var running []string

	for _, n := range e.Topology.Nodes {
		r, err := e.Machine(n.Name).Running()
		if err != nil {
			return nil, err
		}

		if r {
			running = append(running, n.Name)
		}
	}

	return running, nil
}
