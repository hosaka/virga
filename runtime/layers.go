package runtime

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"hosaka.cc/virga/env"
	"hosaka.cc/virga/install"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/release"
	"hosaka.cc/virga/substrate"
	"hosaka.cc/virga/topology"
)

// layerKind is the kind of the lines that restore, build and take a layer.
const layerKind = "layer"

// Layers is what an environment's layers are judged and built with.
type Layers struct {
	Known    []layer.Layer      // the setup's
	Topology *topology.Topology // the setup's, which empty's key is judged by
	Release  string             // the wanted release, "" for the environment's own
	Store    *release.Store     // for a build of installed
	Code     layer.Coder

	Staged func(ctx context.Context) ([]layer.Input, []string, error) // the inputs of the staged copy, from Staged, nil for a setup without a seam

	bound map[op.Definition]string // the file of each command bound in the run that works on them
}

// data is what the layers of an environment at the release version with the settings read, a command's relative path being from dir. Its Staged is bound to ctx, and nil where l's is.
func (l Layers) data(ctx context.Context, version string, settings env.Settings, dir string) layer.Data {
	d := layer.Data{Topology: l.Topology, Release: version, Host: settings, Dir: dir, Bound: l.bound}
	if l.Staged != nil {
		d.Staged = func() ([]layer.Input, []string, error) { return l.Staged(ctx) }
	}

	return d
}

// withBound is l with the commands bound in the run, which its keys take.
func (r *Run) withBound(l Layers) Layers {
	l.bound = r.boundFiles()

	return l
}

// boundFiles is the file of each command bound in the run.
func (r *Run) boundFiles() map[op.Definition]string {
	files := make(map[op.Definition]string, len(r.bound))
	for d, c := range r.bound {
		files[d] = c.file(r.commandDir)
	}

	return files
}

// LayerState is one snapshot of an environment's layers, or a layer the binary knows that has none.
type LayerState struct {
	Layer   string    `json:"layer"`
	Key     string    `json:"key"` // "" when the layer was never built
	Below   string    `json:"below"`
	Taken   time.Time `json:"taken"`
	Current bool      `json:"current"` // its key is the one this binary gives the layer
	Running bool      `json:"running"` // the machines run from it
	Changed []string  `json:"changed"` // what changed since it was taken, when it isn't current
}

// Want is the environment a command or a test asks for.
type Want struct {
	Name       string
	Settings   env.Settings // a new environment's host settings
	Layer      string
	New        bool   // create the environment, refused with env.ErrExists when one of its name is there
	Rebuild    bool   // build Layer even when its key matches
	ReuseStale bool   // restore the newest snapshot of Layer whatever its key
	Command    string // the lock's holder
	Named      *Named // Layer is a named layer, restored only by its whole key
	Test       bool   // a test asks for it, which is refused an environment that holds work done by hand
	Replace    bool   // with Test, it may replace that work
	Layers

	FindSecureBoot bool // find a new environment's Settings.SecureBoot from the host's firmware
}

// Named is a named layer as a test wants it.
type Named struct {
	Below string        // the layer it is taken on
	Code  []layer.Input // the test binary's, Hasher.Tests
}

// route is how an environment gets to a layer.
type route struct {
	recreate bool             // no snapshot of the chain matches, empty's included
	restore  *layer.Manifest  // the stored manifest to restore, nil with recreate
	stale    []string         // what changed, when restore is a stale snapshot that is reused
	build    []layer.Manifest // the wanted manifests to build above it, lowest first
}

// LayerStates are the environment's snapshots, each layer of Known first in chain order, then every other by name, the named ones and those of layers the setup no longer declares. It starts no run, so it takes the modules and dir that Options would give one.
func LayerStates(ctx context.Context, e *env.Env, modules []module.Module, dir string, l Layers) ([]LayerState, error) {
	j, err := judge(ctx, e, modules, dir, l)
	if err != nil {
		return nil, err
	}

	running, err := e.Layer()
	if err != nil {
		return nil, err
	}

	states := []LayerState{}

	for _, k := range j.known {
		of := j.of(k.Name())
		if len(of) == 0 {
			states = append(states, LayerState{Layer: k.Name(), Below: belowName(k)})
		}

		for _, m := range of {
			states = append(states, j.state(m, running))
		}
	}

	for _, m := range j.stored {
		if !j.knows(m.Layer) {
			states = append(states, j.state(m, running))
		}
	}

	return states, nil
}

// RestoreLayer stops the environment by force and brings it back to the snapshot of the layer whose key matches. With reuseStale it takes the newest of that name whatever its key, and says what changed.
func (r *Run) RestoreLayer(ctx context.Context, e *env.Env, l Layers, name string, reuseStale bool) error {
	j, err := judge(ctx, e, r.modules, r.commandDir, r.withBound(l))
	if err != nil {
		return err
	}

	_, known := layer.Find(l.Known, name)

	of := j.of(name)
	if len(of) == 0 {
		text := fmt.Sprintf("layer %s has no snapshot in environment %s", name, e.Name)
		if known {
			text += ". Build it with virga env rebuild " + name
		}

		return refused(text)
	}

	i := slices.IndexFunc(of, j.current)
	if i >= 0 {
		return r.restore(ctx, e, of[i], l.Topology, nil)
	}

	m, _ := newest(of, name)
	changed := j.changed(m)

	if !reuseStale {
		text := fmt.Sprintf("layer %s is stale: %s. Restore it anyway with --reuse-stale", name, strings.Join(changed, ", "))

		// A rebuild can't key the layer either.
		switch {
		case j.unknown != nil:
			text += ", or run it in the directory of its source code"
		case known && j.keys[name] != "":
			text += ", or build it again with virga env rebuild " + name
		}

		return refused(text)
	}

	return r.restore(ctx, e, m, l.Topology, changed)
}

// SnapshotLayer stops the environment and keeps it as the named layer on the layer it runs from, keyed with code, nil for the command line, then deletes the older keys of the name on that layer. It refuses while a node is lost, on empty and on a layer the binary doesn't build, before anything stops.
func (r *Run) SnapshotLayer(ctx context.Context, e *env.Env, l Layers, name string, code []layer.Input) error {
	err := checkNamed(l.Known, name)
	if err != nil {
		return err
	}

	stored, err := storedOf(e)
	if err != nil {
		return err
	}

	below, err := takenOn(e, l.Known, name, stored)
	if err != nil {
		return err
	}

	err = r.StopEnv(ctx, e, false)
	if err != nil {
		return err
	}

	m := layer.NamedManifest(name, below, code)

	err = take(ctx, e, m)
	if err != nil {
		return err
	}

	err = keptByHand(e)
	if err != nil {
		return err
	}

	r.event(Event{Kind: layerKind, Name: name, Status: "taken", Message: "key " + short(m.Key)})

	for _, ref := range olderKeys(stored, m) {
		err = drop(e, ref)
		if err != nil {
			return fmt.Errorf("layer %s is taken, and deleting its older key %s failed: %w. virga env snapshot delete %s %s --key %s deletes it", name, short(ref.Key), err, name, e.Name, short(ref.Key))
		}

		r.event(Event{Kind: layerKind, Name: name, Status: "deleted", Message: "key " + short(ref.Key)})
	}

	return nil
}

// keptByHand takes back that e was used by hand, once a layer holds the work. A test's use stays, since e is still what the test left.
func keptByHand(e *env.Env) error {
	use, err := e.Use()
	if err != nil || use == nil || use.Test {
		return err
	}

	return e.SetUse(nil)
}

// checkNamed refuses a name no named layer can have: one the binary builds, or one no layer can have.
func checkNamed(known []layer.Layer, name string) error {
	_, builds := layer.Find(known, name)
	if builds {
		return refused(fmt.Sprintf("Virga builds a layer %s itself. Give the snapshot another name", name))
	}

	err := layer.CheckName(name)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRefused, err)
	}

	return nil
}

// takenOn is the one of e's stored layers that the named layer name would be taken on now, the one its machines run from. It refuses while a node is lost and what checkTakenOn does.
func takenOn(e *env.Env, known []layer.Layer, name string, stored []layer.Manifest) (layer.Manifest, error) {
	lost, err := e.Lost()
	if err != nil {
		return layer.Manifest{}, err
	}

	err = checkNoneLost(e.Name, lost)
	if err != nil {
		return layer.Manifest{}, err
	}

	running, err := e.Layer()
	if err != nil {
		return layer.Manifest{}, err
	}

	i := slices.IndexFunc(stored, func(m layer.Manifest) bool { return refOf(m) == running })
	if i < 0 {
		return layer.Manifest{}, refused(fmt.Sprintf("environment %s doesn't run from a layer that it has a snapshot of. Go back to one with virga env snapshot restore, or build one with virga env rebuild", e.Name))
	}

	return stored[i], checkTakenOn(known, name, stored[i])
}

// checkTakenOn refuses the named layer name on empty and on a layer the binary doesn't build, since harness.Start starts from none taken there.
func checkTakenOn(known []layer.Layer, name string, on layer.Manifest) error {
	// The first is empty.
	startable := knownNames(known)[1:]
	if slices.Contains(startable, on.Layer) {
		return nil
	}

	why := "which Virga doesn't build here"
	if on.Layer == layer.Empty.Name() {
		why = "whose machines have no system"
	}

	return refused(fmt.Sprintf("the environment runs from the layer %s, %s, so no test could start from %s. First go back to one of the layers %s", on.Layer, why, name, strings.Join(startable, ", ")))
}

// olderKeys are the stored layers of m's name and layer below that have another key.
func olderKeys(stored []layer.Manifest, m layer.Manifest) []env.LayerRef {
	var older []env.LayerRef

	for _, s := range stored {
		if s.Layer == m.Layer && s.Below == m.Below && s.Key != m.Key {
			older = append(older, refOf(s))
		}
	}

	return older
}

// checkNoneLost refuses a layer of environment name while any node is lost, since a layer doesn't keep which are.
func checkNoneLost(name string, lost []string) error {
	if len(lost) == 0 {
		return nil
	}

	return refused(fmt.Sprintf("environment %s has nodes that are lost: %s. A layer can't save that, so rebuild them first with virga env reinstall <node> %s", name, strings.Join(lost, ", "), name))
}

// DeleteLayer deletes the snapshots of the layer and their manifests, the ones whose key starts with key, every one with "", and is what it deleted.
func (r *Run) DeleteLayer(e *env.Env, name, key string) ([]env.LayerRef, error) {
	if name == layer.Empty.Name() {
		return nil, refused(fmt.Sprintf("the layer empty is the environment itself. Delete the environment with virga env delete %s", e.Name))
	}

	manifests, err := e.Manifests()
	if err != nil {
		return nil, err
	}

	refs := slices.DeleteFunc(sortedRefs(manifests), func(ref env.LayerRef) bool {
		return ref.Name != name || !strings.HasPrefix(ref.Key, key)
	})
	if len(refs) == 0 {
		return nil, refused(fmt.Sprintf("environment %s has no snapshot of layer %s whose key starts with %q. virga env snapshot list %s shows the ones it has", e.Name, name, key, e.Name))
	}

	var deleted []env.LayerRef

	for _, ref := range refs {
		err = drop(e, ref)
		if err != nil {
			return deleted, err
		}

		deleted = append(deleted, ref)
	}

	return deleted, nil
}

// PruneLayers deletes every snapshot that isn't current, and is what it deleted.
func (r *Run) PruneLayers(ctx context.Context, e *env.Env, l Layers) ([]env.LayerRef, error) {
	j, err := judge(ctx, e, r.modules, r.commandDir, r.withBound(l))
	if err != nil {
		return nil, err
	}

	if j.unknown != nil {
		return nil, fmt.Errorf("%w: %w, so it can't tell which layers are current. Run it in the directory of its source code", ErrRefused, j.unknown)
	}

	if j.unstaged != nil {
		return nil, fmt.Errorf("%w: Virga can't tell which layers are current: %w", ErrRefused, j.unstaged)
	}

	manifests, err := e.Manifests()
	if err != nil {
		return nil, err
	}

	snapshots, err := anySnapshots(e)
	if err != nil {
		return nil, err
	}

	var deleted []env.LayerRef

	named := map[string]bool{}

	for _, ref := range sortedRefs(manifests) {
		named[env.SnapshotName(ref)] = true

		i := slices.IndexFunc(j.stored, func(m layer.Manifest) bool { return refOf(m) == ref })
		if i >= 0 && (ref.Name == layer.Empty.Name() || j.current(j.stored[i])) {
			continue
		}

		err = drop(e, ref)
		if err != nil {
			return deleted, err
		}

		deleted = append(deleted, ref)
	}

	for _, s := range snapshots {
		if s == env.EmptySnapshot || named[s] {
			continue
		}

		err = e.DeleteSnapshot(s)
		if err != nil {
			return deleted, err
		}

		deleted = append(deleted, leftover(s))
	}

	return deleted, nil
}

// Ensure is the environment at the layer, stopped and locked for Command: created when the host has none or New asks for it, deleted and created again when its empty layer is stale, and the layer restored by its key or built from the highest layer below whose key matches. A named layer is restored and never built. It sets the run's target. On an error it is the environment as the error left it, still locked, and nil when there is none.
func (r *Run) Ensure(ctx context.Context, h *substrate.Host, w Want) (*env.Env, error) {
	w.Layers = r.withBound(w.Layers)

	if w.Named != nil {
		return r.ensureNamed(ctx, h, w)
	}

	top, ok := layer.Find(w.Known, w.Layer)
	if !ok {
		return nil, refused(fmt.Sprintf("there is no layer %s here, only %s", w.Layer, strings.Join(knownNames(w.Known), ", ")))
	}

	name := cmp.Or(w.Name, w.Topology.Name)

	e, err := r.existing(h, name, w)
	if err != nil {
		return nil, err
	}

	version, settings, err := keyedHost(ctx, e, w)
	if err != nil {
		return e, err
	}

	want := func() ([]layer.Manifest, error) {
		return layer.Wanted(top, w.data(ctx, version, settings, r.commandDir), r.modules, w.Code)
	}

	wanted, keyErr := want()
	if keyErr != nil && !lacksKeys(keyErr) {
		return e, keyErr
	}

	var stored []layer.Manifest

	if e != nil {
		stored, err = storedOf(e)
		if err != nil {
			return e, err
		}
	}

	rt := routeTo(wanted, stored, w.Rebuild, w.ReuseStale)

	if keyErr != nil {
		// The layer has no key, so only a stale snapshot that is reused gets there.
		if rt.recreate || len(rt.build) > 0 {
			return e, cantKey(keyErr)
		}

		rt.stale = whyUnkeyed(keyErr)
	}

	if e != nil {
		err = checkReplace(e, w, stored, rt.recreate, wanted[0])
		if err != nil {
			return e, err
		}
	}

	// A new environment's pool, once nothing refused it.
	if e == nil {
		err = r.ensurePool(h, w.Settings.Pool)
		if err != nil {
			return nil, err
		}
	}

	if e == nil && w.FindSecureBoot {
		err = Interruptible(ctx, func(ctx context.Context) (err error) {
			settings.SecureBoot, err = h.SecureBoot(ctx, settings.Pool)

			return err
		})
		if err != nil {
			return nil, err
		}

		// The setting is part of every key.
		wanted, err = want()
		if err != nil {
			return nil, err
		}

		rt = routeTo(wanted, stored, w.Rebuild, w.ReuseStale)
	}

	if rt.recreate {
		from, err := origin(r.commandDir)
		if err != nil {
			return e, err
		}

		spec := env.Spec{Name: name, Topology: w.Topology, Release: version, Settings: settings, Command: w.Command, From: from}

		e, err = r.recreate(h, e, spec, wanted[0], stored)
		if err != nil {
			return e, err
		}
	}

	if rt.restore != nil {
		err = r.restore(ctx, e, *rt.restore, w.Topology, rt.stale)
		if err != nil {
			return e, err
		}
	}

	// After the restore, since the target holds the environment's topology.
	r.setEnv(e)

	err = recordTest(e, w)
	if err != nil {
		return e, err
	}

	for _, m := range rt.build {
		err = r.build(ctx, e, w.Layers, m, version)
		if err != nil {
			return e, fmt.Errorf("layer %s: %w", m.Layer, afterChange(err))
		}
	}

	return e, nil
}

// ensureNamed is the environment at the named layer w asks for, restored by its whole key, or with ReuseStale its newest, and stopped and locked for Command. Nothing below it is built.
func (r *Run) ensureNamed(ctx context.Context, h *substrate.Host, w Want) (*env.Env, error) {
	below, ok := layer.Find(w.Known, w.Named.Below)
	if !ok {
		return nil, refused(fmt.Sprintf("layer %s is on the layer %s, and there is no layer %s here, only %s", w.Layer, w.Named.Below, w.Named.Below, strings.Join(knownNames(w.Known), ", ")))
	}

	err := checkNamed(w.Known, w.Layer)
	if err != nil {
		return nil, err
	}

	name := cmp.Or(w.Name, w.Topology.Name)

	e, err := r.existing(h, name, w)
	if err != nil {
		return nil, err
	}

	if e == nil {
		return nil, noNamedSnapshot(w.Layer, name, noneTaken)
	}

	version, settings, err := keyedHost(ctx, e, w)
	if err != nil {
		return e, err
	}

	wanted, keyErr := layer.Wanted(below, w.data(ctx, version, settings, r.commandDir), r.modules, w.Code)
	if keyErr != nil && !lacksKeys(keyErr) {
		return e, keyErr
	}

	want, keyErr := namedWant(w.Layer, wanted[len(wanted)-1], w.Named.Code, keyErr)

	stored, err := storedOf(e)
	if err != nil {
		return e, err
	}

	m, stale, err := routeToNamed(want, stored, w.ReuseStale, e.Name)

	// The layer has no key, so only a stale snapshot that is reused gets there.
	switch {
	case keyErr != nil && err != nil:
		return e, cantKey(keyErr)
	case keyErr != nil:
		stale = whyUnkeyed(keyErr)
	case err != nil:
		return e, err
	}

	err = checkReplace(e, w, stored, false, wanted[0])
	if err != nil {
		return e, err
	}

	err = r.restore(ctx, e, *m, w.Topology, stale)
	if err != nil {
		return e, err
	}

	r.setEnv(e)

	return e, recordTest(e, w)
}

// checkReplace refuses a test the environment e when that would lose work done by hand, unless the test may replace it: the cluster when it was last used by hand, and with recreate, for which empty is wanted, the stored layers taken by hand.
func checkReplace(e *env.Env, w Want, stored []layer.Manifest, recreate bool, empty layer.Manifest) error {
	if !w.Test || w.Replace {
		return nil
	}

	use, err := e.Use()
	if err != nil {
		return err
	}

	byHand := use != nil && !use.Test

	var lost []string
	if byHand {
		lost = append(lost, "its cluster")
	}

	if recreate {
		lost = append(lost, layersByHand(stored)...)
	}

	if len(lost) == 0 {
		return nil
	}

	text := "environment " + e.Name
	if byHand {
		text += fmt.Sprintf(" was last used by hand, by %s at %s, and", use.Command, use.Time.Format(time.RFC3339))
	}

	ways := "Name another environment for the tests with VIRGA_ENV, or have them replace it with virga test --replace, which sets VIRGA_REPLACE=1"

	if recreate {
		return refused(fmt.Sprintf("%s has to be created again for this test, since %s. That deletes %s. %s", text, whyRecreate(empty, stored), strings.Join(lost, " and "), ways))
	}

	// Named only where the command would take the layer.
	_, err = takenOn(e, w.Known, "", stored)
	if err == nil {
		ways = fmt.Sprintf("Keep it as a layer with virga env snapshot create <layer> %s, or n%s", e.Name, ways[1:])
	}

	return refused(fmt.Sprintf("%s this test would replace its cluster. %s", text, ways))
}

// layersByHand names the stored layers that were taken by hand, in one text, none when there are none.
func layersByHand(stored []layer.Manifest) []string {
	var taken []string

	for _, m := range stored {
		if m.TakenByHand() {
			taken = append(taken, m.Layer)
		}
	}

	if len(taken) == 0 {
		return nil
	}

	return []string{"the layers taken by hand: " + strings.Join(taken, ", ")}
}

// recordTest records that w's test uses e, so work done by hand before it is no longer what e holds.
func recordTest(e *env.Env, w Want) error {
	if !w.Test {
		return nil
	}

	return e.SetUse(&env.Use{Command: w.Command, Test: true, Time: time.Now().UTC().Truncate(time.Second)})
}

// lacksKeys reports whether err of layer.Wanted came with manifests, some without a key.
func lacksKeys(err error) bool {
	return errors.Is(err, layer.ErrUnknownCode) || errors.Is(err, layer.ErrNoStagedCopy)
}

// whyUnkeyed is what changed for a snapshot of a layer that err of layer.Wanted left without a key, that reason alone.
func whyUnkeyed(err error) []string {
	refusal, ok := errors.AsType[unstageable](err)
	if ok {
		return []string{refusal.Error()}
	}

	return []string{err.Error()}
}

// cantKey refuses a layer that err of layer.Wanted left without a key.
func cantKey(err error) error {
	if errors.Is(err, layer.ErrNoStagedCopy) {
		return fmt.Errorf("%w: %w", ErrRefused, err)
	}

	return fmt.Errorf("%w: %w, so it can't build a layer. Run it in the directory of its source code", ErrRefused, err)
}

// existing is the environment of name, locked for w's Command, nil when the host has none. With New it opens none, and refuses a name an environment has.
func (r *Run) existing(h *substrate.Host, name string, w Want) (*env.Env, error) {
	if w.New {
		return nil, env.CheckFree(h, name)
	}

	return r.openLocked(h, name, w.Command)
}

// openLocked is the environment with its lock taken for command, saying whose dead lock it took over, and nil when the host has none.
func (r *Run) openLocked(h *substrate.Host, name, command string) (*env.Env, error) {
	e, err := env.Open(h, name)
	if errors.Is(err, env.ErrNotFound) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	takenFrom, err := e.Lock(command)
	if err != nil {
		return nil, err
	}

	if takenFrom != nil {
		r.Say(envKind, fmt.Sprintf("took over the lock of %s (pid %d on %s), whose process is gone", takenFrom.Command, takenFrom.PID, takenFrom.Host))
	}

	return e, nil
}

// keyedHost is the release and the host settings the keys are made of: e's, the wanted release resolved over its own, or with no e a new environment's.
func keyedHost(ctx context.Context, e *env.Env, w Want) (string, env.Settings, error) {
	if e != nil {
		if w.Release == "" {
			return e.Release, e.Settings, nil
		}

		version, err := w.Store.Resolve(ctx, w.Release)

		return version, e.Settings, err
	}

	version, err := w.Store.Resolve(ctx, cmp.Or(w.Release, w.Topology.Release))
	if err != nil {
		return "", env.Settings{}, err
	}

	settings := w.Settings
	settings.Pool = substrate.PoolName(w.Settings.Pool)

	return version, settings, nil
}

// ensurePool makes sure of the pool a new environment gets, given as it was asked for.
func (r *Run) ensurePool(h *substrate.Host, given string) error {
	pool, created, err := h.EnsurePool(given)
	if err != nil {
		return err
	}

	if created {
		r.Say(envKind, "created the storage pool "+pool+", which every environment shares")
	}

	return nil
}

// origin is where an environment is from: the directory that holds the adapter's directory dir, or the working directory with none.
func origin(dir string) (string, error) {
	if dir == "" {
		return os.Getwd()
	}

	path, err := filepath.Abs(dir)

	return filepath.Dir(path), err
}

// recreate deletes old, when there is one, after saying why and giving up its unfinished operation, then creates the environment of s with empty's manifest.
func (r *Run) recreate(h *substrate.Host, old *env.Env, s env.Spec, empty layer.Manifest, stored []layer.Manifest) (*env.Env, error) {
	if old != nil {
		r.event(Event{Kind: envKind, Name: old.Name, Message: recreating(empty, stored)})

		err := r.abandonUnfinished(ForEnv(old).ID)
		if err != nil {
			return old, err
		}

		_, err = env.Delete(h, old.Name)
		if err != nil {
			return old, err
		}
	}

	e, err := env.Create(h, s)
	if err != nil && old != nil {
		return nil, afterChange(err)
	}

	if err != nil {
		return nil, err
	}

	empty.Taken = time.Now().UTC()

	return e, writeLayer(e, empty)
}

// recreating is the line that says why the environment is deleted and created again, and that every snapshot goes with it.
func recreating(empty layer.Manifest, stored []layer.Manifest) string {
	return whyRecreate(empty, stored) + ". Deleting it with every snapshot it has, the named layers among them, and creating it again"
}

// whyRecreate is why the environment can't be kept: its empty layer is asked for again, or what changed since it was made.
func whyRecreate(empty layer.Manifest, stored []layer.Manifest) string {
	changed := layer.Explain([]layer.Manifest{empty}, func(name string) (layer.Manifest, bool) { return newest(stored, name) })
	if len(changed) == 0 {
		return "rebuilding its empty layer"
	}

	return "its empty layer is stale, " + strings.Join(changed, ", ")
}

// restore gives up e's unfinished operation and brings e back to the snapshot of m with what the modules kept then, the release it was built on and, restored by its key, the topology top it was judged by. stale is what changed, for a stale snapshot that is reused.
func (r *Run) restore(ctx context.Context, e *env.Env, m layer.Manifest, top *topology.Topology, stale []string) error {
	err := r.abandonUnfinished(ForEnv(e).ID)
	if err != nil {
		return err
	}

	// Until every machine is back, they run from no layer.
	err = e.SetLayer(env.LayerRef{})
	if err != nil {
		return err
	}

	ref := refOf(m)

	err = e.Restore(ctx, env.SnapshotName(ref))
	if err != nil {
		return err
	}

	// A stale snapshot that is reused may come from other sections than top's.
	if len(stale) > 0 {
		top = nil
	}

	err = e.Restored(ref, m.Kept, m.Release, top)
	if err != nil {
		return err
	}

	if len(stale) > 0 {
		r.event(Event{Kind: layerKind, Name: m.Layer, Status: "stale", Message: "reused: " + strings.Join(stale, ", ")})

		return nil
	}

	r.event(Event{Kind: layerKind, Name: m.Layer, Status: "restored", Message: "key " + short(m.Key)})

	return nil
}

// build builds the layer of m on what e is now, at the release version, then takes its snapshot. Each staging and each command on the way is held to m's key.
func (r *Run) build(ctx context.Context, e *env.Env, l Layers, m layer.Manifest, version string) error {
	r.event(Event{Kind: layerKind, Name: m.Layer, Status: "building"})

	r.building = &m
	defer func() { r.building = nil }()

	built, _ := layer.Find(l.Known, m.Layer)

	var err error
	if built == layer.Installed {
		err = r.installNodes(ctx, e, l.Store, version)
	} else {
		err = r.runIntents(ctx, e, built)
	}

	if err != nil {
		return err
	}

	err = take(ctx, e, m)
	if err != nil {
		return err
	}

	r.event(Event{Kind: layerKind, Name: m.Layer, Status: "built", Message: "key " + short(m.Key)})

	return nil
}

// installNodes pins e to the release version and installs it on every node, then stops every machine.
func (r *Run) installNodes(ctx context.Context, e *env.Env, store *release.Store, version string) error {
	if version != e.Release {
		err := e.SetRelease(version)
		if err != nil {
			return err
		}
	}

	err := install.Nodes(ctx, e, install.Options{Store: store, Log: r.Lines("install"), Wrap: r.Transport, Modules: r.modules})
	if err != nil {
		return err
	}

	return eachNode(nodesOf(e), func(node string) error { return e.Machine(node).Stop(ctx, stopGrace) })
}

// runIntents starts e, carries out each intent of l in order and stops e.
func (r *Run) runIntents(ctx context.Context, e *env.Env, l layer.Layer) error {
	err := r.StartEnv(ctx, e)
	if err != nil {
		return err
	}

	for _, i := range l.Intents() {
		err = r.operate(ctx, i)
		if err != nil {
			return err
		}
	}

	return r.StopEnv(ctx, e, false)
}

// take snapshots e as the layer of m, with what the modules keep, and makes it the layer e runs from.
func take(ctx context.Context, e *env.Env, m layer.Manifest) error {
	err := e.Snapshot(env.SnapshotName(refOf(m)))
	if err != nil {
		return err
	}

	m.Kept, err = e.Keeper().Load(ctx, "")
	if err != nil {
		return err
	}

	m.Taken = time.Now().UTC()

	return writeLayer(e, m)
}

// writeLayer writes m's manifest and makes it the layer e runs from, in one project update.
func writeLayer(e *env.Env, m layer.Manifest) error {
	doc, err := json.Marshal(m)
	if err != nil {
		return err
	}

	return e.Taken(refOf(m), doc)
}

// drop deletes the snapshot of ref from every machine, empty's excepted, then its manifest.
func drop(e *env.Env, ref env.LayerRef) error {
	snapshot := env.SnapshotName(ref)
	if snapshot != env.EmptySnapshot {
		err := e.DeleteSnapshot(snapshot)
		if err != nil {
			return err
		}
	}

	return e.SetManifest(ref, nil)
}

// changed is an error of a step after the environment changed.
type changed struct {
	text string
	err  error
}

func (c changed) Error() string {
	return c.text
}

// Is matches a wait's timeout or stall alone, which say that the diagnosis was printed.
func (c changed) Is(target error) bool {
	return (target == ErrTimeout || target == ErrStalled) && errors.Is(c.err, target)
}

// afterChange is err of a step after the environment changed, so it refuses nothing, with a refusal's text saying it came after the change.
func afterChange(err error) error {
	text := err.Error()
	if errors.Is(err, ErrRefused) {
		text = strings.Replace(text, ErrRefused.Error(), "refused after the environment changed", 1)
	}

	return changed{text: text, err: err}
}

// abandonUnfinished gives up the unfinished operation of cluster, when it has one, and says so. It refuses one a live process of this host holds.
func (r *Run) abandonUnfinished(cluster string) error {
	rec, err := r.records.Unfinished(cluster)
	if err != nil || rec == nil {
		return err
	}

	err = r.records.Abandon(rec.ID)
	if err != nil {
		return err
	}

	r.Say(envKind, fmt.Sprintf("abandoned the unfinished operation %s, %s", rec.ID, rec.Operation))

	return nil
}

// routeTo decides how to get to the last of wanted, a chain from empty up, given the stored manifests whose snapshots are whole.
func routeTo(wanted, stored []layer.Manifest, rebuild, reuseStale bool) route {
	last := wanted[len(wanted)-1]

	if reuseStale && !rebuild && !slices.ContainsFunc(stored, matches(last)) {
		m, ok := newest(stored, last.Layer)
		if ok {
			return route{restore: &m, stale: explain(wanted, m, stored)}
		}
	}

	top := len(wanted) - 1
	if rebuild {
		top--
	}

	for i := top; i >= 0; i-- {
		j := slices.IndexFunc(stored, matches(wanted[i]))
		if j >= 0 {
			m := stored[j]

			return route{restore: &m, build: wanted[i+1:]}
		}
	}

	return route{recreate: true, build: wanted[1:]}
}

// errNoTestCode is why a named layer a test of no code wants has no key.
var errNoTestCode = fmt.Errorf("%w: the test gave none of its own", layer.ErrUnknownCode)

// namedWant is the manifest of the named layer name a test of code wants on below, and why it has no key: keyErr, below having none, or a test of no code. A successful Tests has the Go version at least, so a test of none couldn't tell its code, and the command line takes a named layer of none.
func namedWant(name string, below layer.Manifest, code []layer.Input, keyErr error) (layer.Manifest, error) {
	if keyErr == nil && len(code) == 0 {
		keyErr = errNoTestCode
	}

	want := layer.NamedManifest(name, below, code)
	if keyErr != nil {
		want.Key = ""
	}

	return want, keyErr
}

// noneTaken is what a refusal of a named layer says when no snapshot of it was taken.
const noneTaken = "none was taken"

// routeToNamed is the stored manifest to restore of want's named layer, the one of its key, else with reuseStale its newest and what changed since it was taken. Otherwise it refuses, naming environment envName.
func routeToNamed(want layer.Manifest, stored []layer.Manifest, reuseStale bool, envName string) (*layer.Manifest, []string, error) {
	i := slices.IndexFunc(stored, matches(want))
	if i >= 0 {
		m := stored[i]

		return &m, nil, nil
	}

	m, ok := newest(stored, want.Layer)
	if !ok {
		return nil, nil, noNamedSnapshot(want.Layer, envName, noneTaken)
	}

	changed := layer.Diff(m, want)
	if !reuseStale {
		return nil, nil, noNamedSnapshot(want.Layer, envName, strings.Join(changed, ", "))
	}

	return &m, changed, nil
}

// noNamedSnapshot refuses the named layer of environment envName, saying why no snapshot of it matches.
func noNamedSnapshot(name, envName, why string) error {
	return refused(fmt.Sprintf("environment %s has no current snapshot of layer %s: %s. The test that calls c.Snapshot(t, %q) takes one. With VIRGA_REUSE_STALE=1 a test starts from a stale one", envName, name, why, name))
}

// matches reports whether a stored manifest is of w's layer and key. A key of "" matches nothing.
func matches(w layer.Manifest) func(layer.Manifest) bool {
	return func(s layer.Manifest) bool { return w.Key != "" && s.Layer == w.Layer && s.Key == w.Key }
}

// newest is the stored manifest of the layer name taken last.
func newest(stored []layer.Manifest, name string) (layer.Manifest, bool) {
	var found layer.Manifest

	ok := false

	for _, m := range stored {
		if m.Layer == name && (!ok || m.Taken.After(found.Taken)) {
			found, ok = m, true
		}
	}

	return found, ok
}

// explain is what changed since the snapshot of m was taken: each layer of wanted against m and the stored manifests below it.
func explain(wanted []layer.Manifest, m layer.Manifest, stored []layer.Manifest) []string {
	chain := down(m, stored)

	return layer.Explain(wanted, func(name string) (layer.Manifest, bool) {
		i := slices.IndexFunc(chain, func(c layer.Manifest) bool { return c.Layer == name })
		if i < 0 {
			return layer.Manifest{}, false
		}

		return chain[i], true
	})
}

// down is m and the stored manifests below it, m first, as far as stored has them.
func down(m layer.Manifest, stored []layer.Manifest) []layer.Manifest {
	chain := []layer.Manifest{m}

	// No chain is longer than stored, and one of manifests edited by hand can loop.
	for len(chain) <= len(stored) {
		i := slices.IndexFunc(stored, func(s layer.Manifest) bool { return s.Layer == m.Below && s.Key == m.BelowKey })
		if i < 0 {
			break
		}

		m = stored[i]
		chain = append(chain, m)
	}

	return chain
}

// whole are the manifests whose snapshot every machine has, by layer and the newest first.
func whole(manifests map[env.LayerRef]json.RawMessage, snapshots []string) ([]layer.Manifest, error) {
	var stored []layer.Manifest

	for _, ref := range sortedRefs(manifests) {
		if !slices.Contains(snapshots, env.SnapshotName(ref)) {
			continue
		}

		var m layer.Manifest

		err := json.Unmarshal(manifests[ref], &m)
		if err != nil {
			return nil, fmt.Errorf("the manifest of layer %s, key %s: %w. virga env snapshot delete %s --key %s deletes it", ref.Name, ref.Key, err, ref.Name, ref.Key)
		}

		stored = append(stored, m)
	}

	slices.SortStableFunc(stored, func(a, b layer.Manifest) int {
		return cmp.Or(strings.Compare(a.Layer, b.Layer), b.Taken.Compare(a.Taken))
	})

	return stored, nil
}

// current reports whether a stored manifest is the one this binary gives its layer: a known layer's by its wanted key, a named one's when the manifest below it is current, and never one of a layer the setup no longer declares.
func current(m layer.Manifest, stored []layer.Manifest, wanted map[string]string) bool {
	for _, c := range down(m, stored) {
		key, known := wanted[c.Layer]

		switch {
		case known:
			return key != "" && c.Key == key
		case c.Built():
			return false
		}
	}

	return false
}

// judgement is what an environment's layers are judged by.
type judgement struct {
	known    []layer.Layer               // every layer the binary knows, in chain order
	wanted   map[string][]layer.Manifest // each known layer's wanted chain, empty's first
	keys     map[string]string           // each known layer's wanted key, "" for one without
	stored   []layer.Manifest            // the manifests whose snapshots are whole, as whole orders them
	unknown  error                       // why the binary can't tell its code, nil when it can
	unstaged error                       // why the repository can't be staged, nil when it can or no layer takes the copy
}

// judge reads e's layers and the wanted keys of the layers the binary knows, made with the modules and the commands of dir.
func judge(ctx context.Context, e *env.Env, modules []module.Module, dir string, l Layers) (*judgement, error) {
	stored, err := storedOf(e)
	if err != nil {
		return nil, err
	}

	j := &judgement{wanted: map[string][]layer.Manifest{}, keys: map[string]string{}, stored: stored}

	for _, k := range append([]layer.Layer{layer.Installed}, l.Known...) {
		for _, c := range k.Chain() {
			if !slices.Contains(j.known, c) {
				j.known = append(j.known, c)
			}
		}
	}

	// Resolve gives a release that is named as it is, so the keys need no lookup.
	data := l.data(ctx, cmp.Or(l.Release, e.Release), e.Settings, dir)

	// The highest first, so a layer below one has its chain already.
	for _, k := range slices.Backward(j.known) {
		if j.knows(k.Name()) {
			continue
		}

		chain, err := layer.Wanted(k, data, modules, l.Code)

		switch {
		case errors.Is(err, layer.ErrUnknownCode):
			j.unknown = err
		case errors.Is(err, layer.ErrNoStagedCopy):
			j.unstaged = err
		case err != nil:
			return nil, err
		}

		for i, m := range chain {
			j.wanted[m.Layer], j.keys[m.Layer] = chain[:i+1], m.Key
		}
	}

	return j, nil
}

// knows reports whether the layer name is one the binary knows.
func (j *judgement) knows(name string) bool {
	_, ok := j.wanted[name]

	return ok
}

// of are the stored manifests of the layer name, the newest first.
func (j *judgement) of(name string) []layer.Manifest {
	return slices.DeleteFunc(slices.Clone(j.stored), func(m layer.Manifest) bool { return m.Layer != name })
}

// current reports whether m is the manifest the binary gives its layer.
func (j *judgement) current(m layer.Manifest) bool {
	return current(m, j.stored, j.keys)
}

// changed is what changed since the snapshot of m was taken, for one that isn't current.
func (j *judgement) changed(m layer.Manifest) []string {
	if j.unknown != nil {
		return whyUnkeyed(j.unknown)
	}

	chain := down(m, j.stored)

	for _, c := range chain {
		wanted, known := j.wanted[c.Layer]

		switch {
		case known && j.unstaged != nil && j.keys[c.Layer] == "":
			return whyUnkeyed(j.unstaged)
		case known:
			return explain(wanted, c, j.stored)
		case c.Built():
			return []string{"layer " + c.Layer + " is no longer one the setup declares"}
		}
	}

	return []string{"the snapshot of layer " + chain[len(chain)-1].Below + " it was taken on is gone"}
}

// state is the state of the stored manifest m, given the layer the machines run from.
func (j *judgement) state(m layer.Manifest, running env.LayerRef) LayerState {
	s := LayerState{Layer: m.Layer, Key: m.Key, Below: m.Below, Taken: m.Taken, Current: j.current(m), Running: refOf(m) == running}
	if !s.Current {
		s.Changed = j.changed(m)
	}

	return s
}

// storedOf are e's manifests whose snapshots are whole.
func storedOf(e *env.Env) ([]layer.Manifest, error) {
	manifests, err := e.Manifests()
	if err != nil {
		return nil, err
	}

	snapshots, err := e.Snapshots()
	if err != nil {
		return nil, err
	}

	return whole(manifests, snapshots)
}

// anySnapshots are the names of the snapshots one machine or more has, each once.
func anySnapshots(e *env.Env) ([]string, error) {
	var names []string

	for _, node := range nodesOf(e) {
		has, err := e.Machine(node).Snapshots()
		if err != nil {
			return nil, err
		}

		for _, name := range has {
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}

	slices.Sort(names)

	return names, nil
}

// leftover is the layer of a snapshot no manifest names, read from its name, <layer>-<the key's first 12>.
func leftover(snapshot string) env.LayerRef {
	i := strings.LastIndexByte(snapshot, '-')
	if i <= 0 || len(snapshot)-i-1 != 12 {
		return env.LayerRef{Name: snapshot}
	}

	return env.LayerRef{Name: snapshot[:i], Key: snapshot[i+1:]}
}

// sortedRefs are the layers of the manifests, by name and key.
func sortedRefs(manifests map[env.LayerRef]json.RawMessage) []env.LayerRef {
	refs := make([]env.LayerRef, 0, len(manifests))
	for ref := range manifests {
		refs = append(refs, ref)
	}

	slices.SortFunc(refs, func(a, b env.LayerRef) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Key, b.Key))
	})

	return refs
}

// refOf names m's snapshot and manifest.
func refOf(m layer.Manifest) env.LayerRef {
	return env.LayerRef{Name: m.Layer, Key: m.Key}
}

// belowName is the name of the layer l is built on, "" for empty.
func belowName(l layer.Layer) string {
	below, ok := l.Below()
	if !ok {
		return ""
	}

	return below.Name()
}

// knownNames are the names of the engine's layers and of known.
func knownNames(known []layer.Layer) []string {
	names := []string{layer.Empty.Name(), layer.Installed.Name()}
	for _, l := range known {
		names = append(names, l.Name())
	}

	return names
}

// short is a key's first 12 characters, as its snapshot's name has them.
func short(key string) string {
	return key[:min(len(key), 12)]
}
