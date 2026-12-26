package linstor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/lxc/incus/v7/shared/api"
	"github.com/pkg/sftp"
	"golang.org/x/sync/errgroup"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// deviceReads is how many devices are read at once over a connection.
const deviceReads = 10

// The reasons of a node whose device wasn't asked for.
const (
	noContainer = "no container runs there"
	noMinor     = "LINSTOR gives no minor of its device"
)

// device is a DRBD device on a node: its size in KiB, or why that wasn't read.
type device struct {
	size   int64
	unread string
}

// observeDevices sets the device sizes of l's exact volumes, reading the nodes with a replica at once and within RequestTimeout. Without such a volume it asks nothing.
func observeDevices(ctx context.Context, t *module.Target, c *model.Cluster, l lists) {
	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	var (
		mu      sync.Mutex
		wg      sync.WaitGroup
		connect = sync.OnceValues(func() (*instanceFiles, error) { return newInstanceFiles(ctx, t, c) })
	)

	for node, volumes := range devicesToRead(l) {
		wg.Go(func() {
			devices := devicesOn(ctx, connect, cluster.From(c), node, volumes)

			mu.Lock()
			defer mu.Unlock()

			for i, v := range volumes {
				v.setDevice(node, devices[i])
			}
		})
	}

	wg.Wait()
}

// devicesToRead are the volumes of l with an exact size, by the nodes that have a replica of any kind. One without a minor isn't among them, and is set as unread.
func devicesToRead(l lists) map[string][]*VolumeDefinition {
	replicas := map[string][]Replica{}
	for _, r := range l.resources {
		replicas[r.Name] = r.Replicas
	}

	exact := map[string][]*VolumeDefinition{}

	for i := range l.volumes {
		v := &l.volumes[i]
		if !v.Exact {
			continue
		}

		for _, r := range replicas[v.Resource] {
			if v.Minor == 0 {
				v.setDevice(r.Node, device{unread: noMinor})

				continue
			}

			exact[r.Node] = append(exact[r.Node], v)
		}
	}

	return exact
}

// setDevice sets what node gave of v's device.
func (v *VolumeDefinition) setDevice(node string, d device) {
	if d.unread != "" {
		if v.DevicesUnread == nil {
			v.DevicesUnread = map[string]string{}
		}

		v.DevicesUnread[node] = d.unread

		return
	}

	if v.Devices == nil {
		v.Devices = map[string]int64{}
	}

	v.Devices[node] = d.size
}

// devicesOn are the devices of volumes on node, in their order, from the first of its containers that can be read. When none can, each has the reason of the last one tried.
func devicesOn(ctx context.Context, connect func() (*instanceFiles, error), local *cluster.State, node string, volumes []*VolumeDefinition) []device {
	if local.Unread != "" {
		return allUnread(volumes, "the instances weren't read: "+local.Unread)
	}

	containers := containersOn(local.Instances, node)
	if len(containers) == 0 {
		return allUnread(volumes, noContainer)
	}

	const read = "the read of the DRBD devices"

	files, err := connect()
	if err != nil {
		return allUnread(volumes, module.WhyUnread(ctx, read, err))
	}

	var reason string

	for _, container := range containers {
		devices, err := files.devicesIn(ctx, container, volumes)
		if err == nil {
			return devices
		}

		reason = module.WhyUnread(ctx, read, fmt.Errorf("%s: %w", refOf(container), err))

		if ctx.Err() != nil {
			break
		}
	}

	return allUnread(volumes, reason)
}

// allUnread are the devices of volumes, none of them read for reason.
func allUnread(volumes []*VolumeDefinition, reason string) []device {
	return slices.Repeat([]device{{unread: reason}}, len(volumes))
}

// containersOn are the containers of instances that run on node, by project and name.
func containersOn(instances []cluster.Instance, node string) []cluster.Instance {
	containers := slices.DeleteFunc(slices.Clone(instances), func(i cluster.Instance) bool {
		return i.Member != node || i.Type != string(api.InstanceTypeContainer) || i.Status != api.Running.String()
	})

	slices.SortFunc(containers, func(a, b cluster.Instance) int { return strings.Compare(refOf(a), refOf(b)) })

	return containers
}

// instanceFiles reads files in the instances of a cluster, through the server of it that answered.
type instanceFiles struct {
	server    *url.URL
	transport http.RoundTripper
}

// newInstanceFiles finds the server of c that answers.
func newInstanceFiles(ctx context.Context, t *module.Target, c *model.Cluster) (*instanceFiles, error) {
	srv, err := t.Cluster(ctx, c)
	if err != nil {
		return nil, err
	}

	info, err := srv.GetConnectionInfo()
	if err != nil {
		return nil, err
	}

	server, err := url.Parse(info.URL)
	if err != nil {
		return nil, err
	}

	client, err := t.HTTPClient()
	if err != nil {
		return nil, err
	}

	return &instanceFiles{server: server, transport: client.Transport}, nil
}

// devicesIn are the devices of volumes as container has them, over one connection and within DialTimeout twice. The error is of the connection, and what container says of a device's file is that device's reason.
func (f *instanceFiles) devicesIn(ctx context.Context, container cluster.Instance, volumes []*VolumeDefinition) ([]device, error) {
	limit := 2 * module.DialTimeout

	ctx, cancel := context.WithTimeoutCause(ctx, limit, fmt.Errorf("the read took over %s", limit))
	defer cancel()

	devices, err := f.readDevices(ctx, container, volumes)
	if err != nil && ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}

	return devices, err
}

// readDevices is what devicesIn reads, for as long as ctx lasts.
func (f *instanceFiles) readDevices(ctx context.Context, container cluster.Instance, volumes []*VolumeDefinition) ([]device, error) {
	files, err := f.connect(ctx, container)
	if err != nil {
		return nil, err
	}

	defer func() { _ = files.Close() }()

	var g errgroup.Group
	g.SetLimit(deviceReads)

	devices := make([]device, len(volumes))

	for i, v := range volumes {
		g.Go(func() error {
			d, err := readDevice(files, v.Minor)
			devices[i] = d

			return err
		})
	}

	return devices, g.Wait()
}

// connect is a client of container's SFTP server, until ctx is over. It tries a handshake that fails once more, since Incus can connect to the container's old server as that exits, and starts a new one for the next connection.
func (f *instanceFiles) connect(ctx context.Context, container cluster.Instance) (*sftp.Client, error) {
	for tries := 1; ; tries++ {
		conn, err := f.open(ctx, container)
		if err != nil {
			return nil, err
		}

		// The transport watches ctx only until the server's answer.
		context.AfterFunc(ctx, func() { _ = conn.Close() })

		files, err := sftp.NewClientPipe(conn, conn)
		if err == nil || tries == 2 {
			return files, err
		}
	}
}

// open is a new connection to container's SFTP server, bound to ctx until it is there, which one of Incus's client isn't.
func (f *instanceFiles) open(ctx context.Context, container cluster.Instance) (io.ReadWriteCloser, error) {
	u := f.server.JoinPath("1.0", "instances", container.Name, "sftp")
	u.RawQuery = url.Values{"project": {container.Project}}.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "sftp")

	// Sent by the transport itself, since a client with a timeout wraps the body into one that can't be written to.
	resp, err := f.transport.RoundTrip(req)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode != http.StatusSwitchingProtocols {
		defer resp.Body.Close()

		var answer api.Response

		_ = json.NewDecoder(resp.Body).Decode(&answer) // an answer that isn't Incus's has its status alone

		return nil, errors.New(strings.TrimSpace(resp.Status + " " + answer.Error))
	}

	conn, ok := resp.Body.(io.ReadWriteCloser)
	if !ok {
		resp.Body.Close()

		return nil, fmt.Errorf("%s, with a connection that can't be written to", resp.Status)
	}

	return conn, nil
}

// readDevice is the DRBD device minor as files have it. An error is of the connection.
func readDevice(files *sftp.Client, minor int) (device, error) {
	name := fmt.Sprintf("/sys/block/drbd%d/size", minor)

	content, err := readFile(files, name)

	switch {
	case err != nil && !ofFile(err):
		return device{}, err
	case err != nil:
		return device{unread: name + ": " + err.Error()}, nil
	}

	// In sectors of 512 bytes, whatever the device's own are.
	sectors, err := strconv.ParseUint(content, 10, 63)

	switch {
	case err != nil:
		return device{unread: fmt.Sprintf("%s has %q", name, content)}, nil
	case sectors == 0:
		// DRBD's device has no size until it has a disk or a peer to take it from.
		return device{unread: name + " is 0 because the device isn't up"}, nil
	}

	return device{size: int64(sectors) / 2}, nil
}

// readFile is what the file name of a number has, without the space around it.
func readFile(files *sftp.Client, name string) (string, error) {
	file, err := files.Open(name)
	if err != nil {
		return "", err
	}

	defer func() { _ = file.Close() }()

	// More than any number takes.
	content, err := io.ReadAll(io.LimitReader(file, 64))

	return strings.TrimSpace(string(content)), err
}

// ofFile holds for an error that the SFTP server gave of a file, and not for one of the connection.
func ofFile(err error) bool {
	_, status := errors.AsType[*sftp.StatusError](err)

	return status || errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission)
}
