package env

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"hosaka.cc/virga/substrate"
	"hosaka.cc/virga/topology"
)

const (
	keyLayer    = "user.virga.layer"
	keyManifest = "user.virga.manifest."
)

// LayerRef names a layer's snapshot by the layer's name and its key.
type LayerRef struct {
	Name string `json:"name"`
	Key  string `json:"key"`
}

// SnapshotName is the snapshot of a layer: "empty" for the empty layer, else the name and the first 12 characters of the key.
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

// Snapshot snapshots every machine under name, all at once. A snapshot of that name some machine already has is replaced.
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

// Restore stops every machine by force and brings each back to the snapshot name, all at once.
func (e *Env) Restore(name string) error {
	return e.each(func(m *substrate.Machine) error {
		err := m.Stop(0)
		if err != nil {
			return err
		}

		return m.Restore(name)
	})
}

// Snapshots are the names of the snapshots every machine has.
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

// DeleteSnapshot deletes the snapshot name of every machine.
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

// Manifests are the documents under user.virga.manifest.<layer>.<key>.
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

// SetManifest writes a layer's manifest. A nil one removes it.
func (e *Env) SetManifest(ref LayerRef, doc json.RawMessage) error {
	return e.Project.SetKeys(map[string]string{manifestKey(ref): string(doc)})
}

// Layer is the layer the machines run from, user.virga.layer, the zero value when none is set.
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

// SetLayer sets the layer the machines run from. The zero ref removes user.virga.layer, for machines that run from no layer.
func (e *Env) SetLayer(ref LayerRef) error {
	value, err := layerValue(ref)
	if err != nil {
		return err
	}

	return e.Project.SetKeys(map[string]string{keyLayer: value})
}

// Taken records the snapshot of ref just taken, in one project update: doc is its manifest, and the machines run from it.
func (e *Env) Taken(ref LayerRef, doc json.RawMessage) error {
	value, err := layerValue(ref)
	if err != nil {
		return err
	}

	return e.Project.SetKeys(map[string]string{manifestKey(ref): string(doc), keyLayer: value})
}

// Restored records the machines brought back to the snapshot of ref, in one project update: they run from ref, kept replaces what every module keeps, and release and top become the environment's unless they are "" and nil.
func (e *Env) Restored(ref LayerRef, kept map[string]json.RawMessage, release string, top *topology.Topology) error {
	set, err := e.keptKeys(kept)
	if err != nil {
		return err
	}

	set[keyLayer], err = layerValue(ref)
	if err != nil {
		return err
	}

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

	e.Release = cmp.Or(release, e.Release)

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

// SetKept replaces what every module keeps with docs, removing the documents of modules docs lacks.
func (e *Env) SetKept(docs map[string]json.RawMessage) error {
	set, err := e.keptKeys(docs)
	if err != nil {
		return err
	}

	return e.Project.SetKeys(set)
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

// SetRelease pins the environment to another release, user.virga.release.
func (e *Env) SetRelease(version string) error {
	err := e.Project.SetKeys(map[string]string{keyRelease: version})
	if err != nil {
		return err
	}

	e.Release = version

	return nil
}

// SetTopology replaces the topology the environment keeps, user.virga.topology.
func (e *Env) SetTopology(top *topology.Topology) error {
	data, err := top.YAML()
	if err != nil {
		return err
	}

	err = e.Project.SetKeys(map[string]string{keyTopology: string(data)})
	if err != nil {
		return err
	}

	e.Topology = top

	return nil
}

// Running are the nodes whose machines run.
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
