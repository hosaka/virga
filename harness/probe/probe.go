// Package probe is the probe of a scenario. A scenario is a Go test that runs
// on an environment, which is a virtual cluster that Virga builds. A probe is a
// small workload that proves that data survived: a container on one member of
// the cluster, with a storage volume that holds a marker.
//
// A module author starts a probe in a scenario, does something to the cluster,
// such as a fault or an update, and then asks whether the marker is still what
// the probe wrote. The scenario gets the probe from
// [hosaka.cc/virga/harness.Cluster.Probe], which calls this package:
//
//	p := c.Probe(t, "node-2")
//	c.Kill(t, "node-1")
//	p.Check(t, probe.MarkerIntact)
//
// Read [Probe] first. [MarkerIntact] and [Gone] are the checks that the package
// has, and a function of your own can be a [Check] too.
//
// # What a probe needs
//
// The container of a probe runs the test binary itself, and no image from an
// image server. [Start] packs the running executable into an image and uploads
// the image to the cluster. That has these effects:
//
//   - The test binary must be statically linked, because the image has no
//     dynamic loader and no shared library. The command virga test builds the
//     tests with CGO_ENABLED=0 for this reason.
//   - A program that imports this package is the probe, and nothing else, when
//     it starts with the environment variable VIRGA_PROBE set. Virga sets the
//     variable in the container. Don't set it anywhere else.
//   - The cluster must have a storage pool. The probe uses the first pool by
//     name, for the root disk of the container and for the volume.
//   - A node has one probe at most. The container and the volume have the name
//     virga-probe- and the name of the node, so a second probe on the same node
//     can't start while the first one exists.
//
// To Incus, a probe is an ordinary container in the default project. It has no
// profile and no network device. So an operation counts it as a workload of the
// cluster, and a power-off of the cluster stops it.
//
// Virga doesn't remove a probe. It stays in the cluster until a scenario brings
// the environment back to a layer.
package probe

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// marker is where the probe's marker is in its container.
const marker = "/data/marker"

// execDeadline bounds an exec, its connection, its operation's wait and its output. Tests shorten it.
var execDeadline = 30 * time.Second

// Probe is one probe: a container on a member of the cluster, and a custom
// storage volume that the container has at /data. The volume holds the marker,
// which is a random text that the probe wrote to a file and synced to the disk
// when it started.
//
// Get a Probe from [hosaka.cc/virga/harness.Cluster.Probe] or from [Start], and
// don't change its fields. Ask about it with [Probe.Check].
type Probe struct {
	// Node is the name of the member that the probe was started on.
	Node string

	// Instance is the name of the probe's container, which is virga-probe-
	// and the name of the node. The custom volume of the probe has the same
	// name.
	Instance string

	// Pool is the storage pool that has the root disk of the container and
	// the volume.
	Pool string

	// Marker is the text that the probe wrote to its volume. It is 32
	// hexadecimal digits.
	Marker string

	target  *module.Target
	cluster *model.Cluster                // the model it was started on, which Gone reaches the cluster by
	url     string                        // its member's own Incus API
	fail    func(t testing.TB, err error) // how a check that doesn't hold fails the test, nil for t.Fatal
}

// Check is a question that a scenario asks about a probe. It returns nil when
// it holds, and otherwise an error that says what it found. [Probe.Check] runs
// a Check and fails the test if it doesn't hold.
//
// [MarkerIntact] and [Gone] are the checks of this package. A function of your
// own can be a Check too. It gets the context of the test as ctx, and it can
// read the exported fields of p.
type Check func(ctx context.Context, p *Probe) error

// MarkerIntact holds when the marker of the probe reads back as the probe wrote
// it, which proves that the volume kept its data.
//
// MarkerIntact asks the Incus API at the address of the probe's node to run the
// probe's executable in the container, and the executable prints the marker
// file. So the node must answer and the container must run. The read fails when
// it takes longer than 30 seconds.
var MarkerIntact Check = checkMarkerIntact

func checkMarkerIntact(ctx context.Context, p *Probe) error {
	got, err := p.exec(ctx, "read", marker)
	if err != nil {
		return err
	}

	if got != p.Marker {
		return fmt.Errorf("its marker reads %q, it was written as %q", got, p.Marker)
	}

	return nil
}

// Gone holds when the cluster has neither the container of the probe nor its
// volume. Use it to prove that nothing of a probe is left, for example after
// the scenario removed the probe's member from the cluster.
//
// Gone connects to the cluster with the model that the probe was started on. In
// an environment it tries the members that were online then.
// [module.Target.Cluster] says in which order.
var Gone Check = checkGone

func checkGone(ctx context.Context, p *Probe) error {
	srv, err := p.target.Cluster(ctx, p.cluster)
	if err != nil {
		return err
	}

	_, _, instanceErr := srv.GetInstance(p.Instance)
	_, _, volumeErr := srv.GetStoragePoolVolume(p.Pool, "custom", p.Instance)

	var left []error

	switch {
	case instanceErr == nil:
		left = append(left, fmt.Errorf("the cluster still has the container %s", p.Instance))
	case !api.StatusErrorCheck(instanceErr, http.StatusNotFound):
		left = append(left, fmt.Errorf("reading the container %s: %w", p.Instance, instanceErr))
	}

	switch {
	case volumeErr == nil:
		left = append(left, fmt.Errorf("the cluster still has the custom volume %s on pool %s", p.Instance, p.Pool))
	case !api.StatusErrorCheck(volumeErr, http.StatusNotFound):
		left = append(left, fmt.Errorf("reading the custom volume %s on pool %s: %w", p.Instance, p.Pool, volumeErr))
	}

	return errors.Join(left...)
}

// Start starts a probe on node and returns it. A scenario usually calls
// [hosaka.cc/virga/harness.Cluster.Probe], which observes the cluster and gives
// Start the target and the model.
//
// t is the target of the cluster, and c is a model of it in which node is a
// member. Start does these things on the cluster:
//
//   - It packs the running executable into an image and uploads the image,
//     unless the cluster has it already.
//   - It creates a custom volume and a container on node, on the first storage
//     pool by name. Both have the name virga-probe- and the name of the node.
//   - It starts the container, writes the marker to the volume and syncs it to
//     the disk.
//
// Start returns an error when node isn't a member in c, when the executable
// isn't statically linked, when the cluster has no storage pool, and when a
// request to the cluster fails. If it fails after it created the volume or the
// container, it leaves them on the cluster.
//
// When a check of the returned probe doesn't hold, [Probe.Check] fails the test
// with t.Fatal.
func Start(ctx context.Context, t *module.Target, c *model.Cluster, node string) (*Probe, error) {
	_, ok := c.Members[node]
	if !ok {
		return nil, fmt.Errorf("%s isn't a member of the cluster, so it can't run a probe", node)
	}

	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("the probe's executable: %w", err)
	}

	info, err := os.Stat(exe)
	if err != nil {
		return nil, fmt.Errorf("the probe's executable: %w", err)
	}

	data, fingerprint, err := image(exe, info.ModTime())
	if err != nil {
		return nil, err
	}

	srv, err := t.Cluster(ctx, c)
	if err != nil {
		return nil, err
	}

	err = upload(ctx, srv, data, fingerprint)
	if err != nil {
		return nil, err
	}

	pools, err := srv.GetStoragePoolNames()
	if err != nil {
		return nil, fmt.Errorf("the cluster's pools: %w", err)
	}

	if len(pools) == 0 {
		return nil, errors.New("the cluster has no pool for a probe")
	}

	p := &Probe{Node: node, Instance: "virga-probe-" + node, Pool: slices.Min(pools), target: t, cluster: c, url: "https://" + c.Nodes[node].Address}

	err = p.create(ctx, srv.UseTarget(node), fingerprint)
	if err != nil {
		return nil, fmt.Errorf("probe %s on %s: %w", p.Instance, node, err)
	}

	b := make([]byte, 16)
	_, _ = rand.Read(b) // it never fails, it crashes the program
	p.Marker = hex.EncodeToString(b)

	_, err = p.exec(ctx, "write", marker, p.Marker)
	if err != nil {
		return nil, fmt.Errorf("probe %s on %s: writing its marker: %w", p.Instance, node, err)
	}

	return p, nil
}

// StartWithFail does what [Start] does, and it also sets how the probe fails a
// test. When a check of the returned probe doesn't hold, [Probe.Check] calls
// fail with the test and the error, in place of t.Fatal. fail must end the
// test.
//
// [hosaka.cc/virga/harness.Cluster.Probe] calls StartWithFail, so that a probe
// fails a scenario as the other tools of the scenario do. A module author
// doesn't call it.
func StartWithFail(ctx context.Context, t *module.Target, c *model.Cluster, node string, fail func(t testing.TB, err error)) (*Probe, error) {
	p, err := Start(ctx, t, c, node)
	if err != nil {
		return nil, err
	}

	p.fail = fail

	return p, nil
}

// Check runs check on the probe and fails the test if it doesn't hold. check
// gets the context of t, so it ends when the test ends. The error of the
// failure names the container and the node of the probe.
//
// A probe from [hosaka.cc/virga/harness.Cluster.Probe] fails the test as the
// methods of that Cluster do: it prints a diagnosis of the nodes first. A probe
// from [Start] fails the test with t.Fatal.
func (p *Probe) Check(t testing.TB, check Check) {
	t.Helper()

	err := check(t.Context(), p)
	if err == nil {
		return
	}

	err = fmt.Errorf("probe %s on %s: %w", p.Instance, p.Node, err)

	if p.fail == nil {
		t.Fatal(err)
	}

	p.fail(t, err)
}

// upload gives the cluster the image unless it has it, and checks that Incus fingerprints it the same.
func upload(ctx context.Context, srv incus.InstanceServer, data []byte, fingerprint string) error {
	_, _, err := srv.GetImage(fingerprint)
	if err == nil {
		return nil
	}

	if !api.StatusErrorCheck(err, http.StatusNotFound) {
		return fmt.Errorf("the probe's image %s: %w", fingerprint, err)
	}

	op, err := srv.CreateImage(api.ImagesPost{}, &incus.ImageCreateArgs{MetaFile: bytes.NewReader(data)})
	if err == nil {
		err = op.WaitContext(ctx)
	}

	if err != nil {
		return fmt.Errorf("uploading the probe's image: %w", err)
	}

	got, ok := op.Get().Metadata["fingerprint"].(string)
	if !ok || got != fingerprint {
		return fmt.Errorf("Incus fingerprints the probe's image as %v, not %s", op.Get().Metadata["fingerprint"], fingerprint)
	}

	return nil
}

// create makes the probe's volume and container on its member and starts it.
func (p *Probe) create(ctx context.Context, member incus.InstanceServer, fingerprint string) error {
	err := member.CreateStoragePoolVolume(p.Pool, api.StorageVolumesPost{Name: p.Instance, Type: "custom"})
	if err != nil {
		return fmt.Errorf("creating its volume on pool %s: %w", p.Pool, err)
	}

	op, err := member.CreateInstance(api.InstancesPost{
		Name:   p.Instance,
		Type:   api.InstanceTypeContainer,
		Source: api.InstanceSource{Type: "image", Fingerprint: fingerprint},
		InstancePut: api.InstancePut{
			Profiles: []string{}, // no profile, so the container has only the devices below
			Config:   map[string]string{"environment.VIRGA_PROBE": "1"},
			Devices: map[string]map[string]string{
				"root": {"type": "disk", "path": "/", "pool": p.Pool},
				"data": {"type": "disk", "path": "/data", "pool": p.Pool, "source": p.Instance},
			},
		},
	})
	if err == nil {
		err = op.WaitContext(ctx)
	}

	if err != nil {
		return fmt.Errorf("creating its container: %w", err)
	}

	op, err = member.UpdateInstanceState(p.Instance, api.InstanceStatePut{Action: "start", Timeout: -1}, "")
	if err == nil {
		err = op.WaitContext(ctx)
	}

	if err != nil {
		return fmt.Errorf("starting its container: %w", err)
	}

	return nil
}

// exec runs the probe's executable with args in its container through its member's own Incus within execDeadline, and returns what it printed before trailer.
func (p *Probe) exec(ctx context.Context, args ...string) (string, error) {
	command := append([]string{"/sbin/init"}, args...)

	bounded, cancel := context.WithTimeout(ctx, execDeadline)
	defer cancel()

	out, err := p.output(bounded, command)

	switch {
	case err == nil:
		return out, nil
	case ctx.Err() != nil:
		return "", ctx.Err()
	case errors.Is(bounded.Err(), context.DeadlineExceeded):
		return "", fmt.Errorf("exec %s on %s: no answer within %s", strings.Join(command, " "), p.Node, execDeadline)
	default:
		return "", fmt.Errorf("exec %s on %s: %w", strings.Join(command, " "), p.Node, err)
	}
}

// output runs command in the probe's container within ctx and returns its whole output.
func (p *Probe) output(ctx context.Context, command []string) (string, error) {
	srv, err := p.target.Incus(ctx, p.url)
	if err != nil {
		return "", fmt.Errorf("the Incus at %s: %w", p.url, err)
	}

	var stdout, stderr bytes.Buffer

	done := make(chan bool)

	op, err := srv.ExecInstance(p.Instance, api.InstanceExecPost{Command: command, WaitForWS: true}, &incus.InstanceExecArgs{
		Stdout:   &stdout,
		Stderr:   &stderr,
		DataDone: done,
	})
	if err == nil {
		err = op.WaitContext(ctx)
	}

	if err != nil {
		return "", err
	}

	select {
	case <-done:
	case <-ctx.Done():
		return "", ctx.Err()
	}

	code, ok := op.Get().Metadata["return"].(float64)
	if !ok {
		return "", errors.New("no exit code")
	}

	if code != 0 {
		return "", fmt.Errorf("exited with %d: %s", int(code), strings.TrimSpace(stdout.String()+stderr.String()))
	}

	return whole(stdout.String())
}

// whole is stdout without trailer, or an error when the output lacks it and so was cut short.
func whole(stdout string) (string, error) {
	text, ok := strings.CutSuffix(stdout, trailer)
	if !ok {
		return "", fmt.Errorf("its output was cut short after %d bytes, before %q", len(stdout), strings.TrimSpace(trailer))
	}

	return text, nil
}
