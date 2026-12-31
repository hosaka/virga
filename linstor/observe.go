package linstor

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"

	apiconsts "github.com/LINBIT/golinstor"
	golinstor "github.com/LINBIT/golinstor/client"
	osapi "github.com/lxc/incus-os/incus-osd/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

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

// Observe reads the module's part from the cluster behind t and returns it as a
// *[State]. Virga calls it in each observation, after the modules incusos and
// cluster. It changes nothing on the cluster.
//
// Observe reads three things at the same time, and each read has
// [module.RequestTimeout]:
//
//   - The satellite of every node of c, from the part of the incusos module and
//     from the IncusOS API of the node. It also looks up the IP addresses of
//     the node.
//   - What Incus has in its pools on LINSTOR, from the Incus API of the
//     cluster.
//   - The controller that the Incus of the cluster uses, with its lists, from
//     the REST API of the controller.
//
// After the lists of the controller, it looks for the instance that the
// controller runs in. It also reads the sizes of the DRBD devices, through a
// container that runs on each node. It takes the section of the topology from
// c, and the document that the module kept from kept.
//
// When a read fails, Observe puts the reason into the part and returns no
// error. It returns an error when kept isn't the JSON of a [Kept], and when ctx
// ended.
func (Module) Observe(ctx context.Context, t *module.Target, c *model.Cluster, kept json.RawMessage) (any, error) {
	s := &State{}

	if len(kept) > 0 {
		err := json.Unmarshal(kept, &s.Kept)
		if err != nil {
			return nil, fmt.Errorf("what linstor kept: %w", err)
		}
	}

	// The operations' gates report a section SettingsOf refuses.
	s.Settings, _ = SettingsOf(c.Topology)

	var (
		wg sync.WaitGroup
		l  lists
	)

	wg.Go(func() { s.Nodes = observeNodes(ctx, t, c, s.Settings) })
	wg.Go(func() { s.Incus, s.ResourceGroups, s.IncusUnread = observeIncus(ctx, t, c) })
	wg.Go(func() { s.Controller, l, s.Unread = observeController(ctx, t, c) })

	wg.Wait()

	// A cancelled observation is no model, rather than one where nothing answered.
	err := ctx.Err()
	if err != nil {
		return nil, err
	}

	s.Satellites, s.Resources, s.Volumes, s.PlaceCounts = l.satellites, l.resources, l.volumes, l.placeCounts
	s.PlacesOn = map[string][]string{}

	for pool, group := range s.ResourceGroups {
		pools, listed := l.groups[group]
		if listed {
			s.PlacesOn[pool] = pools
		}
	}

	return s, nil
}

// observeNodes reads the satellite of every node of c, and looks its address up meanwhile.
func observeNodes(ctx context.Context, t *module.Target, c *model.Cluster, settings *Settings) map[string]Node {
	var (
		mu      sync.Mutex
		wg      sync.WaitGroup
		members = map[string]Node{}
	)

	for name := range c.Nodes {
		wg.Go(func() {
			var (
				lookup    sync.WaitGroup
				addresses []string
				unread    string
			)

			lookup.Go(func() { addresses, unread = cluster.Resolve(ctx, hostOf(c.Nodes[name].Address)) })

			m := observeMember(ctx, t, c, name)
			m.Diskless = settings != nil && settings.isDiskless(name)

			lookup.Wait()

			m.Addresses, m.AddressesUnread = addresses, unread

			mu.Lock()
			defer mu.Unlock()

			members[name] = m
		})
	}

	wg.Wait()

	return members
}

// observeMember is node's satellite, from what the incusos module read of the application and from the node's LINSTOR service.
func observeMember(ctx context.Context, t *module.Target, c *model.Cluster, node string) Node {
	read := incusos.From(c).Nodes[node]
	app, installed := read.Applications[application]

	switch {
	case read.Unread != "":
		return Node{Unread: read.Unread}
	case app.Unread != "":
		return Node{Unread: app.Unread}
	case !installed:
		return Node{}
	}

	// IncusOS has "1.35.3 [202612151427]", the version its next start runs and the image that version is from.
	staged, _, _ := strings.Cut(app.FriendlyVersion, " ")
	m := Node{Staged: staged, Pinned: app.Pinned}

	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	client, err := incusos.NodeClient(t.To(c, node), c, node)
	if err != nil {
		m.Unread = err.Error()

		return m
	}

	var service osapi.ServiceLinstor

	err = client.Get(ctx, servicePath, &service)
	if err != nil {
		m.Unread = module.WhyUnread(ctx, "the LINSTOR service's read", err)
	}

	m.Enabled = service.Config.Enabled

	return m
}

// hostOf is the host of a node's address, a host:port.
func hostOf(address string) string {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return address
	}

	return host
}

// lists are what the controller lists.
type lists struct {
	satellites  map[string]Satellite
	resources   []Resource
	volumes     []VolumeDefinition
	groups      map[string][]string // by resource group, the storage pools it places on
	placeCounts map[string]int      // by resource group, nil when none has one
}

// emptyLists are lists of nothing.
func emptyLists() lists {
	return lists{satellites: map[string]Satellite{}, resources: []Resource{}, volumes: []VolumeDefinition{}, groups: map[string][]string{}}
}

// observeController reads the controller c's Incus uses, its lists, and then the instance it runs in beside the devices of its volumes. When one list can't be read all are empty, and unread says why.
func observeController(ctx context.Context, t *module.Target, c *model.Cluster) (ctl Controller, l lists, unread string) {
	ctl.Connection = connectionOf(c)
	if ctl.Connection == "" {
		return Controller{}, emptyLists(), ""
	}

	client, err := newControllerClient(ctx, t, c)
	if err != nil {
		reason := module.WhyUnread(ctx, "the controller's read", err)
		ctl.Unread, ctl.InstanceUnread = reason, reason

		return ctl, emptyLists(), reason
	}

	ctl.Version, l, ctl.Unread, unread = readController(ctx, client)

	var wg sync.WaitGroup

	wg.Go(func() { findInstance(ctx, t, c, client.BaseURL().Hostname(), &ctl) })
	wg.Go(func() { observeDevices(ctx, t, c, l) })

	wg.Wait()

	return ctl, l, unread
}

// readController reads the controller's version and its lists within RequestTimeout, and why either couldn't be read.
func readController(ctx context.Context, client *controllerClient) (version string, l lists, unread, listsUnread string) {
	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	answer, err := client.Controller.GetVersion(ctx)
	if err != nil {
		unread = module.WhyUnread(ctx, "the controller's read", err)

		return "", emptyLists(), unread, unread
	}

	l, err = readLists(ctx, client)
	if err != nil {
		return answer.Version, emptyLists(), "", module.WhyUnread(ctx, "the read of the controller's lists", err)
	}

	return answer.Version, l, "", ""
}

// readLists reads the controller's nodes with their storage pools, its resources with their volumes, and how its resource groups place them.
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

	groups, err := client.ResourceGroups.GetAll(ctx)
	if err != nil {
		return lists{}, fmt.Errorf("the resource groups: %w", err)
	}

	l := emptyLists()
	l.placeCounts = placeCounts(groups)

	for _, g := range groups {
		l.groups[g.Name] = append([]string{}, g.SelectFilter.StoragePoolList...)
	}

	for _, n := range nodes {
		l.satellites[n.Name] = Satellite{Address: satelliteAddress(n), Connection: n.ConnectionStatus, StoragePools: storagePools(n.Name, pools), OSPools: osPools(n.Name, pools)}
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

// satelliteAddress is the address of n's active interface, or of its first when none is, "" when it has none.
func satelliteAddress(n golinstor.Node) string {
	if len(n.NetInterfaces) == 0 {
		return ""
	}

	active := slices.IndexFunc(n.NetInterfaces, func(i golinstor.NetInterface) bool { return i.IsActive })

	address := n.NetInterfaces[max(active, 0)].Address
	if address == nil {
		return ""
	}

	return address.String()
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

// osPools are the IncusOS pools under node's ZFS storage pools of pools, by storage pool, nil when it has none.
func osPools(node string, pools []golinstor.StoragePool) map[string]string {
	var under map[string]string

	for _, p := range pools {
		if p.NodeName != node || p.ProviderKind != golinstor.ZFS && p.ProviderKind != golinstor.ZFS_THIN {
			continue
		}

		// The dataset is named from its pool down, such as "linstor/linstor".
		pool, _, _ := strings.Cut(p.Props[datasetProperty], "/")
		if pool == "" {
			continue
		}

		if under == nil {
			under = map[string]string{}
		}

		under[p.StoragePoolName] = pool
	}

	return under
}

// placeCounts are the place counts of the groups that have one, by name, nil when none has.
func placeCounts(groups []golinstor.ResourceGroup) map[string]int {
	var counts map[string]int

	for _, g := range groups {
		if g.SelectFilter.PlaceCount == 0 {
			continue
		}

		if counts == nil {
			counts = map[string]int{}
		}

		counts[g.Name] = int(g.SelectFilter.PlaceCount)
	}

	return counts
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

		for _, layer := range v.LayerData {
			drbd, ok := layer.Data.(*golinstor.DrbdVolumeDefinition)
			if ok {
				volume.Minor = int(drbd.MinorNumber)
			}
		}

		volumes = append(volumes, volume)
	}

	return volumes
}
