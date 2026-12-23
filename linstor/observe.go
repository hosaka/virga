package linstor

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"sync"

	apiconsts "github.com/LINBIT/golinstor"
	golinstor "github.com/LINBIT/golinstor/client"
	osapi "github.com/lxc/incus-os/incus-osd/api"
	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// driver is the storage driver of an Incus pool on LINSTOR.
const driver = "linstor"

// The properties of a resource definition the module reads, the first three as Incus sets them.
const (
	typeProperty     = "Aux/Incus/type"
	nameProperty     = "Aux/Incus/name"
	snapshotProperty = "Aux/Incus/snapshot-name/" // followed by the snapshot's name in Incus
	exactProperty    = "DrbdOptions/ExactSize"
)

const (
	// hostnameProperty is the property of a node with its hostname, which DRBD names its peers by.
	hostnameProperty = "NodeUname"

	// disklessPool is the storage pool LINSTOR gives every node.
	disklessPool = "DfltDisklessStorPool"

	// established is the replication state of a peer in sync.
	established = "Established"
)

const (
	// prefixKey is the config key of an Incus pool with what its volumes' names in LINSTOR start with, defaultPrefix when unset.
	prefixKey     = "linstor.volume.prefix"
	defaultPrefix = "incus-volume-"
)

// The types Incus gives a volume.
const (
	containerVolume = "container"
	vmVolume        = "virtual-machine"
	imageVolume     = "image"
	customVolume    = "custom"
)

// linstorTypes are the types of Incus's volumes as LINSTOR has them.
var linstorTypes = map[string]string{
	containerVolume: "containers",
	vmVolume:        "virtual-machines",
	imageVolume:     "images",
	customVolume:    "custom",
}

// Observe reads each node's satellite in parallel with the controller and what Incus has in the LINSTOR pool, each within RequestTimeout. What can't be read is recorded with the reason.
func (Module) Observe(ctx context.Context, t *module.Target, c *model.Cluster, _ json.RawMessage) (any, error) {
	s := &State{}

	if c.Topology != nil {
		// The operations' gates report a section SettingsOf refuses.
		s.Settings, _ = SettingsOf(c.Topology)
	}

	var wg sync.WaitGroup

	wg.Go(func() { s.Members = observeMembers(ctx, t, c, s.Settings) })
	wg.Go(func() { s.Incus, s.IncusUnread = observeIncus(ctx, t, c) })
	wg.Go(func() {
		var l lists

		s.Controller, l, s.Unread = observeController(ctx, t, c)
		s.Satellites, s.Resources, s.Volumes = l.satellites, l.resources, l.volumes
	})

	wg.Wait()

	// A cancelled observation is no model, rather than one where nothing answered.
	err := ctx.Err()
	if err != nil {
		return nil, err
	}

	return s, nil
}

// observeMembers reads the satellite of every node of c.
func observeMembers(ctx context.Context, t *module.Target, c *model.Cluster, settings *Settings) map[string]Member {
	var (
		mu      sync.Mutex
		wg      sync.WaitGroup
		members = map[string]Member{}
	)

	for name := range c.Nodes {
		wg.Go(func() {
			m := observeMember(ctx, t, c, name)
			m.Diskless = settings != nil && slices.Contains(settings.Diskless, name)

			mu.Lock()
			defer mu.Unlock()

			members[name] = m
		})
	}

	wg.Wait()

	return members
}

// observeMember is node's satellite, from what the incusos module read of the application and from the node's LINSTOR service.
func observeMember(ctx context.Context, t *module.Target, c *model.Cluster, node string) Member {
	read := incusos.From(c).Nodes[node]
	app, installed := read.Applications[application]

	switch {
	case read.Unread != "":
		return Member{Unread: read.Unread}
	case app.Unread != "":
		return Member{Unread: app.Unread}
	case !installed:
		return Member{}
	}

	// IncusOS has "1.35.3 [202612151427]", the version its next start runs and the image that version is from.
	staged, _, _ := strings.Cut(app.FriendlyVersion, " ")
	m := Member{Staged: staged, Pinned: app.Pinned}

	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	client, err := osClient(t, c, node)
	if err != nil {
		m.Unread = err.Error()

		return m
	}

	var service osapi.ServiceLinstor

	err = client.Get(ctx, "/1.0/services/linstor", &service)
	if err != nil {
		m.Unread = reason(ctx, "the LINSTOR service's read", err)
	}

	m.Enabled = service.Config.Enabled

	return m
}

// lists are what the controller lists.
type lists struct {
	satellites map[string]Satellite
	resources  []Resource
	volumes    []VolumeDefinition
}

// emptyLists are lists of nothing.
func emptyLists() lists {
	return lists{satellites: map[string]Satellite{}, resources: []Resource{}, volumes: []VolumeDefinition{}}
}

// observeController reads the controller c's Incus uses, its lists and then the instance it runs in. When one list can't be read all are empty, and unread says why.
func observeController(ctx context.Context, t *module.Target, c *model.Cluster) (ctl Controller, l lists, unread string) {
	if c.Server == nil || c.Server.Config[connectionKey] == "" {
		return Controller{}, emptyLists(), ""
	}

	ctl.Connection = c.Server.Config[connectionKey]

	client, err := newControllerClient(t, ctl.Connection)
	if err != nil {
		ctl.Unread = err.Error()

		return ctl, emptyLists(), ctl.Unread
	}

	ctl.Version, l, ctl.Unread, unread = readController(ctx, client)

	findInstance(ctx, t, c, client.BaseURL(), &ctl)

	return ctl, l, unread
}

// readController reads the controller's version and its lists within RequestTimeout, and why either couldn't be read.
func readController(ctx context.Context, client *controllerClient) (version string, l lists, unread, listsUnread string) {
	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	answer, err := client.Controller.GetVersion(ctx)
	if err != nil {
		unread = reason(ctx, "the controller's read", err)

		return "", emptyLists(), unread, unread
	}

	l, err = readLists(ctx, client)
	if err != nil {
		return answer.Version, emptyLists(), "", reason(ctx, "the read of the controller's lists", err)
	}

	return answer.Version, l, "", ""
}

// readLists reads the controller's nodes with their storage pools, and its resources with their volumes.
func readLists(ctx context.Context, client *controllerClient) (lists, error) {
	nodes, err := client.Nodes.GetAll(ctx)
	if err != nil {
		return lists{}, fmt.Errorf("the nodes: %w", err)
	}

	pools, err := client.Nodes.GetStoragePoolView(ctx)
	if err != nil {
		return lists{}, fmt.Errorf("the storage pools: %w", err)
	}

	views, err := client.replicaViews(ctx)
	if err != nil {
		return lists{}, fmt.Errorf("the resources: %w", err)
	}

	// Read after the replicas, so none is of a definition that came later.
	definitions, err := client.ResourceDefinitions.GetAll(ctx, golinstor.RDGetAllRequest{WithVolumeDefinitions: true})
	if err != nil {
		return lists{}, fmt.Errorf("the resource definitions: %w", err)
	}

	l := emptyLists()

	for _, n := range nodes {
		l.satellites[n.Name] = Satellite{Address: satelliteAddress(n), Connection: n.ConnectionStatus, StoragePools: storagePools(n.Name, pools)}
	}

	replicas := replicasByResource(views, nodes)

	for _, d := range definitions {
		l.resources = append(l.resources, resourceOf(d, replicas[d.Name]))
		l.volumes = append(l.volumes, volumesOf(d)...)
	}

	slices.SortFunc(l.resources, func(a, b Resource) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(l.volumes, func(a, b VolumeDefinition) int {
		return cmp.Or(strings.Compare(a.Resource, b.Resource), cmp.Compare(a.Number, b.Number))
	})

	return l, nil
}

// satelliteAddress is the address of n's active interface, or of its first when none is, "" without any.
func satelliteAddress(n golinstor.Node) string {
	if len(n.NetInterfaces) == 0 {
		return ""
	}

	active := slices.IndexFunc(n.NetInterfaces, func(i golinstor.NetInterface) bool { return i.IsActive })

	return n.NetInterfaces[max(active, 0)].Address.String()
}

// storagePools are node's storage pools of pools but the one every node has, by name.
func storagePools(node string, pools []golinstor.StoragePool) []string {
	names := []string{}

	for _, p := range pools {
		if p.NodeName == node && p.StoragePoolName != disklessPool {
			names = append(names, p.StoragePoolName)
		}
	}

	slices.Sort(names)

	return names
}

// replicasByResource are the replicas of views by resource name, each resource's by node, their peers named as nodes has them.
func replicasByResource(views []replicaView, nodes []golinstor.Node) map[string][]Replica {
	names := map[string]string{}
	for _, n := range nodes {
		names[n.Props[hostnameProperty]] = n.Name
	}

	replicas := map[string][]Replica{}
	for _, v := range views {
		replicas[v.Name] = append(replicas[v.Name], replicaOf(v, names))
	}

	for _, of := range replicas {
		slices.SortFunc(of, func(a, b Replica) int { return strings.Compare(a.Node, b.Node) })
	}

	return replicas
}

// replicaOf is the replica v is of. names are LINSTOR's node names by hostname, and a peer they lack keeps its hostname.
func replicaOf(v replicaView, names map[string]string) Replica {
	r := Replica{
		Node:        v.Node,
		Diskless:    slices.Contains(v.Flags, apiconsts.FlagDiskless),
		InUse:       v.State.InUse,
		Deleting:    slices.Contains(v.Flags, apiconsts.FlagDelete) || slices.Contains(v.Flags, apiconsts.FlagDrbdDelete),
		Disks:       []string{},
		Connections: map[string]string{},
		Replication: map[string]string{},
	}

	for hostname, connection := range v.LayerObject.DRBD.Connections {
		r.Connections[cmp.Or(names[hostname], hostname)] = connection.Message
	}

	for _, volume := range v.Volumes {
		r.Disks = append(r.Disks, volume.State.DiskState)

		for peer, state := range volume.State.ReplicationStates {
			// A volume that is behind isn't hidden by one that is in sync.
			if r.Replication[peer] == "" || r.Replication[peer] == established {
				r.Replication[peer] = state.ReplicationState
			}
		}
	}

	return r
}

// resourceOf is the resource d defines. Of d's properties it takes the names Incus gave the volume and its snapshots alone.
func resourceOf(d golinstor.ResourceDefinitionWithVolumeDefinition, replicas []Replica) Resource {
	r := Resource{Name: d.Name, IncusType: d.Props[typeProperty], IncusName: d.Props[nameProperty], Snapshots: []string{}, Replicas: replicas}

	if replicas == nil {
		r.Replicas = []Replica{}
	}

	for key := range d.Props {
		snapshot, ok := strings.CutPrefix(key, snapshotProperty)
		if ok {
			r.Snapshots = append(r.Snapshots, snapshot)
		}
	}

	slices.Sort(r.Snapshots)

	return r
}

// volumesOf are the volumes d defines.
func volumesOf(d golinstor.ResourceDefinitionWithVolumeDefinition) []VolumeDefinition {
	var volumes []VolumeDefinition

	for _, v := range d.VolumeDefinitions {
		volume := VolumeDefinition{Resource: d.Name, SizeKiB: int64(v.SizeKib), Exact: strings.EqualFold(d.Props[exactProperty], apiconsts.ValTrue)}

		if v.VolumeNumber != nil {
			volume.Number = int(*v.VolumeNumber)
		}

		volumes = append(volumes, volume)
	}

	return volumes
}

// findInstance sets the instance of the default project that owns address on ctl, or why it couldn't be found. It reads the instances' addresses only while the run's last observation doesn't have the instance.
func findInstance(ctx context.Context, t *module.Target, c *model.Cluster, address *url.URL, ctl *Controller) {
	local := cluster.From(c)
	if local.Unread != "" {
		ctl.InstanceUnread = "the instances weren't read: " + local.Unread

		return
	}

	i := knownInstance(t, local.Instances, ctl.Connection)
	if i == nil {
		ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
		defer cancel()

		var err error

		i, err = instanceAt(ctx, t, c, local.Instances, address.Hostname())
		if err != nil {
			ctl.InstanceUnread = reason(ctx, "the read of the instances' addresses", err)
		}
	}

	if i != nil {
		ctl.Project, ctl.Instance, ctl.Member = i.Project, i.Name, i.Member
	}
}

// knownInstance is the one of instances the run's last observation had for the controller at connection, nil when it had none, or when connection lists several, of which another may answer now.
func knownInstance(t *module.Target, instances []cluster.Instance, connection string) *cluster.Instance {
	if t.Earlier == nil || !t.Earlier.HasPart(moduleName) || strings.Contains(connection, ",") {
		return nil
	}

	earlier := From(t.Earlier).Controller
	if earlier.Instance == "" || earlier.Connection != connection {
		return nil
	}

	i := slices.IndexFunc(instances, func(i cluster.Instance) bool { return i.Project == earlier.Project && i.Name == earlier.Instance })
	if i < 0 {
		return nil
	}

	return &instances[i]
}

// instanceAt is the one of instances in the default project that has address, nil when none has. Its error is why one that may have it couldn't be read.
func instanceAt(ctx context.Context, t *module.Target, c *model.Cluster, instances []cluster.Instance, address string) (*cluster.Instance, error) {
	candidates := slices.DeleteFunc(slices.Clone(instances), func(i cluster.Instance) bool {
		return i.Project != api.ProjectDefaultName || i.Status == api.Stopped.String()
	})
	if len(candidates) == 0 {
		return nil, nil
	}

	srv, err := t.Cluster(ctx, c)
	if err != nil {
		return nil, err
	}

	var reasons []error

	for _, i := range candidates {
		state, _, err := srv.UseProject(i.Project).GetInstanceState(i.Name)
		if err != nil {
			reasons = append(reasons, fmt.Errorf("instance %s: %w", i.Name, err))

			continue
		}

		if hasAddress(state, address) {
			return &i, nil
		}
	}

	return nil, errors.Join(reasons...)
}

// hasAddress reports whether an instance in state has address, other than for itself alone.
func hasAddress(state *api.InstanceState, address string) bool {
	for _, network := range state.Network {
		for _, a := range network.Addresses {
			if a.Address == address && a.Scope == "global" {
				return true
			}
		}
	}

	return false
}

// observeIncus are the volumes and snapshots Incus has in the pools on LINSTOR, by the names LINSTOR has for them and in their order, within RequestTimeout. When a list can't be read there are none, and unread says why.
func observeIncus(ctx context.Context, t *module.Target, c *model.Cluster) (names []string, unread string) {
	local := cluster.From(c)
	if local.PoolsUnread != "" {
		return []string{}, "the pools weren't read: " + local.PoolsUnread
	}

	pools := slices.DeleteFunc(slices.Sorted(maps.Keys(local.Drivers)), func(pool string) bool { return local.Drivers[pool].Name != driver })
	if len(pools) == 0 {
		return []string{}, ""
	}

	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	srv, err := t.Cluster(ctx, c)
	if err != nil {
		return []string{}, reason(ctx, "the read of Incus's volumes", err)
	}

	names = []string{}

	for _, pool := range pools {
		volumes, err := readVolumes(srv, pool)
		if err != nil {
			return []string{}, reason(ctx, "the read of Incus's volumes", fmt.Errorf("pool %s: %w", pool, err))
		}

		names = append(names, volumes...)
	}

	slices.Sort(names)

	return names, ""
}

// readVolumes are pool's volumes of every project and their snapshots, which Incus leaves out of its list of volumes, by LINSTOR's names.
func readVolumes(srv incus.InstanceServer, pool string) ([]string, error) {
	p, _, err := srv.GetStoragePool(pool)
	if err != nil {
		return nil, err
	}

	volumes, err := srv.GetStoragePoolVolumesAllProjects(pool)
	if err != nil {
		return nil, fmt.Errorf("the volumes: %w", err)
	}

	var names []string

	for _, v := range volumes {
		name := linstorName(cmp.Or(p.Config[prefixKey], defaultPrefix), v)
		names = append(names, name)

		if v.Type == imageVolume {
			continue
		}

		snapshots, err := srv.UseProject(v.Project).GetStoragePoolVolumeSnapshotNames(pool, v.Type, v.Name)
		if err != nil {
			return nil, fmt.Errorf("the snapshots of %s %s: %w", v.Type, v.Name, err)
		}

		for _, snapshot := range snapshots {
			names = append(names, name+"/"+snapshot)
		}
	}

	return names, nil
}

// linstorName is v by its resource definition's Aux/Incus/type and Aux/Incus/name, in a pool whose volumes start with prefix.
func linstorName(prefix string, v api.StorageVolume) string {
	name := v.Name

	// Incus puts the project before a custom volume in any project, and before an instance outside the default one.
	if v.Type == customVolume || (v.Type != imageVolume && v.Project != api.ProjectDefaultName) {
		name = v.Project + "_" + name
	}

	return linstorTypes[v.Type] + "/" + prefix + name
}

// reason is why a read failed, on one line, naming the read and its deadline when ctx's passed.
func reason(ctx context.Context, read string, err error) string {
	text := strings.ReplaceAll(err.Error(), "\n", ", ")

	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Sprintf("%s took over %s: %s", read, module.RequestTimeout, text)
	}

	return text
}
