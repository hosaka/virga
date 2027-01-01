package engine

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/install"
	"hosaka.cc/virga/internal/layerkey"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/seam"
)

// SetInterval sets how often a wait or a step observes and asks its probe, for the rest of the test.
func SetInterval(t *testing.T, d time.Duration) {
	before, probeBefore := interval, probeInterval
	interval, probeInterval = d, d

	t.Cleanup(func() {
		interval, probeInterval = before, probeBefore
	})
}

// SetSlow sets how long a step runs until its line says so, for the rest of the test.
func SetSlow(t *testing.T, d time.Duration) {
	before := slow
	slow = d

	t.Cleanup(func() { slow = before })
}

// Origin is where an environment created by a run with the command directory dir is from.
func Origin(dir string) (string, error) {
	return origin(dir)
}

// HolderOf is the holder that process pid of this host is.
func HolderOf(pid int) (Holder, error) {
	return holderOf(pid)
}

// GatesHold holds when every gate of intent's plan on the model holds.
func GatesHold(modules []module.Module, intent op.Intent) model.Check {
	return gatesHold(modules, intent)
}

// Workspace stages the repository as a step's Workspace does.
func (r *Run) Workspace(ctx context.Context) (*seam.Workspace, error) {
	return r.workspace(ctx)
}

// Unstageable reports whether err says why the repository can't be staged.
func Unstageable(err error) bool {
	_, ok := errors.AsType[unstageable](err)

	return ok
}

// SetListDeadline sets how long git may take to list a repository, for the rest of the test.
func SetListDeadline(t *testing.T, d time.Duration) {
	before := listDeadline
	listDeadline = d

	t.Cleanup(func() {
		listDeadline = before
	})
}

// SetPostDeadline sets the postconditions' deadline for the rest of the test.
func SetPostDeadline(t *testing.T, d time.Duration) {
	before := postDeadline
	postDeadline = d

	t.Cleanup(func() {
		postDeadline = before
	})
}

// Route is how routeTo says an environment gets to a layer.
type Route struct {
	Recreate bool
	Restore  *layerkey.Manifest
	Stale    []string
	Build    []layerkey.Manifest
}

// RouteTo decides how to get to the last of wanted.
func RouteTo(wanted, stored []layerkey.Manifest, rebuild, reuseStale bool) Route {
	r := routeTo(wanted, stored, rebuild, reuseStale)

	return Route{Recreate: r.recreate, Restore: r.restore, Stale: r.stale, Build: r.build}
}

// RouteToNamed is the stored manifest of want's named layer to restore, and what changed when it is stale.
func RouteToNamed(want layerkey.Manifest, stored []layerkey.Manifest, reuseStale bool, envName string) (*layerkey.Manifest, []string, error) {
	return routeToNamed(want, stored, reuseStale, envName)
}

// NamedWant is the manifest of the named layer a test of code wants on below, and why it has no key.
func NamedWant(name string, below layerkey.Manifest, code []layerkey.Input, keyErr error) (layerkey.Manifest, error) {
	return namedWant(name, below, code, keyErr)
}

// Build builds the layer of m on what e is, at its own release, then takes its snapshot.
func (r *Run) Build(ctx context.Context, e *env.Env, l Layers, m layerkey.Manifest) error {
	return r.build(ctx, e, l, m, e.Release)
}

// Whole are the manifests whose snapshot every machine has.
func Whole(manifests map[env.LayerRef]json.RawMessage, snapshots []string) ([]layerkey.Manifest, error) {
	return whole(manifests, snapshots)
}

// Current reports whether a stored manifest is the one this binary gives its layer.
func Current(m layerkey.Manifest, stored []layerkey.Manifest, wanted map[string]string) bool {
	return current(m, stored, wanted)
}

// Changed is what changed since the snapshot of m was taken, given each known layer's wanted chain.
func Changed(m layerkey.Manifest, stored []layerkey.Manifest, wanted map[string][]layerkey.Manifest) []string {
	j := judgement{stored: stored, wanted: wanted}

	return j.changed(m)
}

// OlderKeys are the stored layers of m's name and layer below that have another key.
func OlderKeys(stored []layerkey.Manifest, m layerkey.Manifest) []env.LayerRef {
	return olderKeys(stored, m)
}

// CheckTakenOn refuses the named layer name on empty and on a layer the binary doesn't build.
func CheckTakenOn(known []layer.Layer, name string, on layerkey.Manifest) error {
	return checkTakenOn(known, name, on)
}

// AbandonUnfinished gives up the unfinished operation of cluster.
func (r *Run) AbandonUnfinished(cluster string) error {
	return r.abandonUnfinished(cluster)
}

// Recreating is the line that says why the environment is deleted and created again.
func Recreating(empty layerkey.Manifest, stored []layerkey.Manifest) string {
	return recreating(empty, stored)
}

// AfterChange is err of a step that came after the environment changed.
func AfterChange(err error) error {
	return afterChange(err)
}

// SetPauseInterval sets how often a test that waits on a person reads whether it may go on, for the rest of the test.
func SetPauseInterval(t *testing.T, d time.Duration) {
	before := pauseInterval
	pauseInterval = d

	t.Cleanup(func() {
		pauseInterval = before
	})
}

// SetCommandGrace sets how long an interrupted command may take to end before it is killed, for the rest of the test.
func SetCommandGrace(t *testing.T, d time.Duration) {
	before := commandGrace
	commandGrace = d

	t.Cleanup(func() {
		commandGrace = before
	})
}

// CheckNoneLost refuses a layer of the environment name while any node is lost.
func CheckNoneLost(name string, lost []string) error {
	return checkNoneLost(name, lost)
}

// OperateOnceGatesHold waits within deadline until the gates of q's plan hold, then runs q on the environment lab planned from the model they held on.
func (r *Run) OperateOnceGatesHold(ctx context.Context, q Request, deadline time.Duration) error {
	return r.operateOnceGatesHold(ctx, &env.Env{Name: "lab"}, nil, q, deadline)
}

// SetWaitInterval sets how often Records.Wait reads a record, for the rest of the test.
func SetWaitInterval(t *testing.T, d time.Duration) {
	before := waitInterval
	waitInterval = d

	t.Cleanup(func() {
		waitInterval = before
	})
}

// SetInstallAll sets how the nodes of an environment are installed, for the rest of the test.
func SetInstallAll(t *testing.T, nodes func(ctx context.Context, e *env.Env, o install.Options) error) {
	before := installAll
	installAll = nodes

	t.Cleanup(func() {
		installAll = before
	})
}

// SetRemoveAll sets how a client configuration's directory is removed, for the rest of the test.
func SetRemoveAll(t *testing.T, remove func(string) error) {
	before := removeAll
	removeAll = remove

	t.Cleanup(func() {
		removeAll = before
	})
}
