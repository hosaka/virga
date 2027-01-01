package incusos

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"hosaka.cc/virga/internal/seed"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/release"
	"hosaka.cc/virga/topology"
)

// copyChunk is how much of the raw image is copied between two looks at the context.
const copyChunk = 64 << 20

// media is virga incusos media.
var media = op.Local{
	Name:    "media",
	Summary: "Build the image that installs IncusOS on a real node",
	Description: `Build the image that installs IncusOS on a real node. Write the image to a USB stick and
boot the node from it. Any machine that boots from the stick installs IncusOS on the disk
that hardware.install selects, so don't boot another machine from it.

The image is the release's raw image together with the node's own settings. These come
from hardware, in the node's entry in the topology:

  install       the disk to install on, and whether to overwrite data on it. Required
  network       interfaces, bonds, VLANs, DNS, time and proxy
  update        the channel to follow, and how often to check for updates
  provider      the server that updates come from
  services      services of IncusOS, such as ovn, tailscale or iscsi
  applications  applications to install beside Incus, such as gpu-support

Leave out the others if the defaults of IncusOS suit you. For example, a node with a
fixed address and OVN:

    nodes:
      - name: node-1
        address: 10.0.0.11
        hardware:
          install:
            target: {id: nvme-Samsung_SSD_990}
          network:
            interfaces:
              - name: lan
                hwaddr: 00:16:3e:12:34:56
                addresses: [10.0.0.11/24]
                routes: [{to: 0.0.0.0/0, via: 10.0.0.1}]
                roles: [management, cluster, instances]
            dns: {nameservers: [10.0.0.1]}
          services:
            ovn:
              enabled: true
              database: tcp:10.0.0.11:6642
              tunnel_address: 10.0.0.11
              tunnel_protocol: geneve

Every field is described at https://linuxcontainers.org/incus-os/docs/main/reference/seed/

Virga adds the hostname, domain and time zone from the topology where network doesn't set
them, the application incus, and the applications that the loaded modules need.

Virga also adds a client certificate that the node will trust, so that Virga can reach the
node once it is installed. This is client.crt of your Incus client. If your client has
another certificate for the cluster's remote, name the remote with --remote.

The command refuses a node whose hardware still has a field that virga init left out. It
also refuses a node whose hardware.network has no interface, bond or VLAN with a name
that a module's section of the topology names. It fails if the index of the release isn't
signed by the IncusOS project.

The image has the file mode 0600, so that only you can read it, because it may hold a
password or a private key. A file that exists isn't overwritten. A build that fails leaves
no file behind.`,
	Examples: []string{
		"virga incusos media node-1",
		"virga incusos media node-1 --remote home",
		"virga incusos media node-1 --release 202612151427 --output /tmp/node-1.img",
		"virga incusos media node-1 --architecture aarch64",
	},
	Args: []op.Arg{
		{Name: "node", Help: "the node to build the image for, by its name in the topology", Positional: true},
		{Name: "remote", Help: "the Incus remote of the cluster, whose client certificate the node will trust (default client.crt)"},
		{Name: "release", Help: "the IncusOS release to install (default the newest on stable)"},
		{Name: "architecture", Help: "the architecture of the node, x86_64 or aarch64 (default this machine's)"},
		{Name: "output", Help: "the path of the image (default <node>-<release>.img in the working directory)"},
	},
	Run: runMedia,
}

// Locals returns the local commands of the module. It has one, virga incusos
// media, which builds the image that installs IncusOS on a real node. A local
// command reaches no cluster and has no plan.
func (Module) Locals() []op.Local {
	return []op.Local{media}
}

func runMedia(ctx context.Context, in op.LocalInput, values map[string][]string) error {
	value := func(name string) string {
		if len(values[name]) == 0 {
			return ""
		}

		return values[name][0]
	}

	certificate, err := in.ClientCertificate(value("remote"))
	if err != nil {
		return err
	}

	o := MediaOptions{
		Topology:          in.Topology,
		Node:              value("node"),
		Release:           value("release"),
		Architecture:      value("architecture"),
		Output:            value("output"),
		Store:             in.Store,
		Seeds:             in.Seeds(value("node")),
		ClientCertificate: certificate,
	}

	path, version, err := buildMedia(ctx, o)
	if err != nil {
		return err
	}

	_, _ = fmt.Fprintf(in.Out, "wrote %s: IncusOS %s for %s. Write the whole file to a USB stick\n", path, version, o.Node)

	return nil
}

// MediaOptions are what [Media] builds an install image from.
type MediaOptions struct {
	// Topology is the description of the cluster that has the node. The
	// hardware section of the node's entry gives the configuration of the
	// install.
	Topology *topology.Topology

	// Node is the name of the node in Topology.
	Node string

	// Release is the release of IncusOS to install. If it is "", Media
	// takes the newest release on the channel of Store.
	Release string

	// Architecture is the architecture of the node, "x86_64" or "aarch64".
	// If it is "", it is the architecture of this machine.
	Architecture string

	// Output is the path of the image to write. If it is "", the image is
	// <node>-<release>.img in the working directory.
	Output string

	// Store is the release store, which is the directory that keeps
	// downloaded releases. Media takes the release from it.
	Store *release.Store

	// Seeds is what the loaded modules add to the seeds of the node, such
	// as more IncusOS applications. The seeds are the files from which
	// IncusOS reads the configuration of a node during the install.
	Seeds module.Seeds

	// ClientCertificate is the client certificate, as PEM, that the
	// installed node will trust. Media refuses an empty one.
	ClientCertificate string
}

// Media writes the image that installs IncusOS on one real node, and returns
// the absolute path of the image. The command virga incusos media does the
// same. Media reaches no cluster.
//
// The image is the raw image of the release with the seeds of the node in its
// seed partition. The seeds are the files from which IncusOS reads the
// configuration of a node during the install. Media builds them from the
// hardware section of the node in the topology, from the Seeds of o, and from
// the ClientCertificate of o.
//
// The image has the file mode 0600, because it can hold a password or a private
// key. Media overwrites no file. If the build fails or ctx ends, Media removes
// the file that it began to write.
//
// The error wraps [op.ErrRefused] when o has no ClientCertificate, when
// something exists at the path of the output, when the seeds can't be built,
// for example because the topology lacks the node, and when a field of the
// node's hardware has the value [LeftOut]. Media also returns an error when the
// index of the release isn't signed by the IncusOS project.
func Media(ctx context.Context, o MediaOptions) (string, error) {
	path, _, err := buildMedia(ctx, o)

	return path, err
}

// buildMedia writes the node's install image, and returns its path and the release it installs.
func buildMedia(ctx context.Context, o MediaOptions) (path, version string, err error) {
	if o.ClientCertificate == "" {
		return "", "", fmt.Errorf("%w: the Incus client has no client.crt with its client.key for %s to trust. Make them with incus remote generate-certificate", op.ErrRefused, o.Node)
	}

	if o.Output != "" {
		err = refuseExisting(o.Output)
		if err != nil {
			return "", "", err
		}
	}

	files, err := seed.Real(o.Topology, o.Node, o.ClientCertificate, o.Seeds)
	if err != nil {
		return "", "", fmt.Errorf("%w: %w", op.ErrRefused, err)
	}

	err = refuseLeftOut(o.Topology, o.Node)
	if err != nil {
		return "", "", err
	}

	seeds, err := seed.Tar(files)
	if err != nil {
		return "", "", err
	}

	store := fullStore(o.Store)

	version, err = store.Resolve(ctx, o.Release)
	if err != nil {
		return "", "", err
	}

	path, err = filepath.Abs(cmp.Or(o.Output, o.Node+"-"+version+".img"))
	if err != nil {
		return "", "", err
	}

	err = refuseExisting(path)
	if err != nil {
		return "", "", err
	}

	idx, err := store.Ensure(ctx, version)
	if err != nil {
		return "", "", err
	}

	err = verifyIndex(idx.Signed)
	if err != nil {
		return "", "", fmt.Errorf("the index of release %s isn't signed by upstream: %w", version, err)
	}

	raw, err := store.Raw(ctx, version, o.Architecture)
	if err != nil {
		return "", "", err
	}

	out, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return "", "", outputExists(path)
	}

	if err != nil {
		return "", "", err
	}

	err = errors.Join(writeMedia(ctx, raw, out, seeds), out.Close())
	if err != nil {
		return "", "", errors.Join(err, os.Remove(path))
	}

	return path, version, nil
}

// refuseLeftOut refuses a node whose hardware has a field with the value LeftOut. t must have the node.
func refuseLeftOut(t *topology.Topology, node string) error {
	i := slices.IndexFunc(t.Nodes, func(n topology.Node) bool { return n.Name == node })

	paths := LeftOutIn(t.Nodes[i].Hardware)
	if len(paths) == 0 {
		return nil
	}

	fields, last := "1 field", len(paths)-1
	named := paths[last]

	if last > 0 {
		fields = fmt.Sprintf("%d fields", len(paths))
		named = strings.Join(paths[:last], ", ") + " and " + named
	}

	return fmt.Errorf("%w: node %s: hardware has %s that virga init left out, %s. Put the value in, or remove the field", op.ErrRefused, node, fields, named)
}

// refuseExisting refuses an output at path when something is there already.
func refuseExisting(path string) error {
	_, err := os.Lstat(path)

	switch {
	case err == nil:
		return outputExists(path)
	case errors.Is(err, fs.ErrNotExist):
		return nil
	default:
		return err
	}
}

func outputExists(path string) error {
	return fmt.Errorf("%w: %s exists already. Delete it or name another output", op.ErrRefused, path)
}

// writeMedia writes the raw image at path raw to out, with the seeds, a tar, in its seed partition.
func writeMedia(ctx context.Context, raw string, out *os.File, seeds []byte) error {
	in, err := os.Open(raw)
	if err != nil {
		return err
	}

	defer in.Close()

	err = copyUntilDone(ctx, out, in)
	if err != nil {
		return err
	}

	return seed.Inject(out, out, seeds)
}

// copyUntilDone copies src to dst until src ends, or ctx does.
func copyUntilDone(ctx context.Context, dst io.Writer, src io.Reader) error {
	for {
		err := ctx.Err()
		if err != nil {
			return err
		}

		_, err = io.CopyN(dst, src, copyChunk)
		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return err
		}
	}
}
