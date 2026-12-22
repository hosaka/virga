// Package probe is a small workload that proves data survived: a container with a marker on a volume.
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

// Probe is a container on a member with a volume that holds a marker.
type Probe struct {
	Node     string // the member it runs on
	Instance string // its container's name, and its custom volume's
	Pool     string // the pool of its root disk and its volume
	Marker   string // what it wrote to its volume

	target  *module.Target
	cluster *model.Cluster                // the model it was started on, which Gone reaches the cluster by
	url     string                        // its member's own Incus API
	fail    func(t testing.TB, err error) // how a check that doesn't hold fails the test, nil for t.Fatal
}

// Check is what a scenario asks of a probe.
type Check func(ctx context.Context, p *Probe) error

// MarkerIntact holds when the probe's marker reads back as it was written.
var MarkerIntact Check = func(ctx context.Context, p *Probe) error {
	got, err := p.exec(ctx, "read", marker)
	if err != nil {
		return err
	}

	if got != p.Marker {
		return fmt.Errorf("its marker reads %q, it was written as %q", got, p.Marker)
	}

	return nil
}

// Gone holds when the cluster has neither the probe's container nor its volume.
var Gone Check = func(ctx context.Context, p *Probe) error {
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

// Start uploads the probe's image when the cluster lacks it, starts the probe on node, writes its marker and syncs it. A check of the probe that doesn't hold fails the test with t.Fatal.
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

// StartWithFail is Start whose probe fails a test through fail when a check doesn't hold, as the harness fails one.
func StartWithFail(ctx context.Context, t *module.Target, c *model.Cluster, node string, fail func(t testing.TB, err error)) (*Probe, error) {
	p, err := Start(ctx, t, c, node)
	if err != nil {
		return nil, err
	}

	p.fail = fail

	return p, nil
}

// Check fails the test when check doesn't hold.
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
