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

	"github.com/lxc/incus/v7/shared/cliconfig"

	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/release"
	"hosaka.cc/virga/seed"
	"hosaka.cc/virga/topology"
)

// copyChunk is how much of the raw image is copied between two looks at the context.
const copyChunk = 64 << 20

// media is virga incusos media.
var media = op.Local{
	Name:    "media",
	Summary: "Build the install image of a real node",
	Description: `Build the install image of a real node: the release's raw image with the node's seeds
in its seed partition, for a USB stick. Whoever boots the stick installs IncusOS on
the disk the node's hardware.install picks.

The seeds come from the node's hardware in the topology, and the modules add the
applications they need. Unless hardware.network sets them, its hostname is the node's
name and its domain and timezone are the topology's. The node trusts the Incus client's
own certificate, client.crt, and not one that a remote has for itself. The release's
index has to be signed by upstream.

Only you can read the image, since the seeds may hold a key or a password. An output
that exists is refused, and a failure leaves none.`,
	Examples: []string{
		"virga incusos media node-1",
		"virga incusos media node-1 --release 202612151427 --output /tmp/node-1.img",
		"virga incusos media node-1 --architecture aarch64",
	},
	Args: []op.Arg{
		{Name: "node", Help: "the topology's node to build the image for", Positional: true},
		{Name: "release", Help: "the IncusOS release to install, the newest on stable without it"},
		{Name: "architecture", Help: "the node's architecture, x86_64 or aarch64, this machine's without it"},
		{Name: "output", Help: "the image's path, <node>-<release>.img in the working directory without it"},
	},
	Run: runMedia,
}

// Locals are the module's local commands.
func (Module) Locals() []op.Local {
	return []op.Local{media}
}

func runMedia(ctx context.Context, in op.LocalInput, values map[string][]string) error {
	certificate, err := clientCertificate()
	if err != nil {
		return err
	}

	value := func(name string) string {
		if len(values[name]) == 0 {
			return ""
		}

		return values[name][0]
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

// clientCertificate is the Incus client's own certificate, PEM, empty unless the client has the certificate and its key.
func clientCertificate() (string, error) {
	conf, err := cliconfig.LoadConfig("")
	if err != nil {
		return "", err
	}

	if !conf.HasClientCertificate() {
		return "", nil
	}

	data, err := os.ReadFile(conf.ConfigPath("client.crt"))

	return string(data), err
}

// MediaOptions are what an install image is built from.
type MediaOptions struct {
	Topology          *topology.Topology
	Node              string
	Release           string // "" is the newest on stable
	Architecture      string // "" is the workstation's
	Output            string // "" is <node>-<release>.img in the working directory
	Store             *release.Store
	Seeds             module.Seeds // the modules' part in the node's seeds
	ClientCertificate string       // PEM
}

// Media writes the node's install image and returns its path.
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

	seeds, err := seed.Tar(files)
	if err != nil {
		return "", "", err
	}

	version, err = o.Store.Resolve(ctx, o.Release)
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

	idx, err := o.Store.Ensure(ctx, version)
	if err != nil {
		return "", "", err
	}

	_, err = release.ParseVerifiedIndex(idx.Signed, indexRoot())
	if err != nil {
		return "", "", fmt.Errorf("the index of release %s isn't signed by upstream: %w", version, err)
	}

	raw, err := o.Store.Raw(ctx, version, o.Architecture)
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
