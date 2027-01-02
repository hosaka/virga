// Package cluster is the module of Virga that owns the cluster as Incus sees
// it: its members, its instances, its storage pools and the certificates that
// it trusts.
//
// The module has the operations that form a cluster, add a member, remove a
// member, and power the whole cluster off and on. An operation is a command
// that changes a cluster, such as virga cluster join. It reads the cluster,
// decides a plan, and only then acts.
//
// To use the module, add a [Module] to the Modules of your
// [hosaka.cc/virga.Setup] and [Clustered] to its Layers. Add an
// [incusos.Module] to the Modules too, because this module reads its part.
//
// A module of your own uses this package to read what this module observed, to
// judge it with the checks, and to take part in the operations.
//
// # The part
//
// The model is the state of one cluster as Virga read it at one moment, and a
// part is what one module reads and owns in the model. The part of this module
// is a [State], and [From] returns it from a model. It has the answer of each
// node, the instances, the status of each storage pool on each member, and
// more. If your module calls From, name "cluster" in its Reads.
//
// # The checks
//
// A check is a function that judges a model. [Healthy] is the check behind
// virga cluster healthy. [PoolSources] is the part of it that compares the
// source of each storage pool with the topology. [Described] is the check behind
// virga cluster described, which compares the topology with the cluster.
// [MemberIs], [PoolsCreatedOn] and [PoolCreated] make a check for one member or
// one pool. Give a check to a gate, a wait or a postcondition of a plan, or to a
// test.
//
// # The operations
//
// The operations are [Bootstrap], [Join], [Remove], [PowerOff] and [PowerOn].
// Each has a type for its arguments, such as [JoinArgs]. A call such as
// Join.With(JoinArgs{Node: "node-3"}) returns the intent to run the operation,
// which a layer and a test take.
//
// A module of your own takes part in an operation when it implements a hook
// interface of that operation. Virga calls the hook while it makes the plan,
// and the hook adds gates, steps and waits of its own to the plan. Each hook
// gets the model that the plan is made from. When an operation is resumed,
// Virga makes the plan again from the model that it recorded when the operation
// started, so the model shows the cluster as it was before the earlier run
// changed it. The hook interfaces are:
//
//   - [Bootstrapper] takes part in a bootstrap, at the point where the cluster
//     is formed.
//   - [Joiner] takes part in a join, before and after the node joins.
//     [MemberConfigurer] and [DriveOwner] answer what a join asks, and
//     [WipeRefuser] refuses a value of --wipe.
//   - [Remover] takes part in the removal of a member.
//   - [PowerOffer] takes part in a power-off, and [PowerOner] in a power-on.
//   - [Infrastructure] names the instances that the cluster itself needs.
//
// A power-off and a power-on sort the instances into two kinds. Infrastructure
// is each instance that a module names with [Infrastructure], such as the
// instance that the controller of LINSTOR runs in. Every other instance is an
// app. A power-off stops the apps, and the infrastructure runs until its member
// goes off. A power-on waits for the infrastructure and then starts the apps.
//
// [Bootstraps], [PowerOffBegan] and [AppStartsBegan] tell a hook more about the
// plan that it adds to.
//
// # The layer
//
// An environment is a virtual cluster that Virga builds for tests, and a layer
// is the saved state of a whole environment at one point of its build.
// [Clustered] is the layer in which the cluster is formed. Build the layers of
// your own on it.
//
// # Functions for the code of a module
//
//   - [Exec] runs a command in an instance.
//   - [StartInstance] starts an instance, and [IsRunning] says whether a status
//     is that of an instance that runs.
//   - [HoldersOf] finds the instance that has an address.
//   - [EvacuationOf] says what the evacuation of a member does to the instances
//     on it.
//   - [DefinePool] defines a storage pool of Incus on one member, and
//     [CreatePool] creates it for the cluster.
//
// # The topology
//
// A topology is the description of a cluster. The module reads its section
// cluster, which lists the storage pools that every member gets. [Settings] is
// that section.
//
// # What Virga's own modules call
//
// Some names are exported because the linstor and ovn modules of Virga call
// them: [SettingsOf], [CheckLayout], [Settings.PoolSpecs], [CheckStorage],
// [Resolve], [ReadInError], [InfrastructureOf], [WithLocalPools], [Enumerated]
// and [NoState]. A module of your own can call them, but it usually has no
// reason to.
package cluster

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"
	"sync"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"
	"github.com/lxc/incus/v7/shared/util"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/topology"
)

// The types Incus gives a custom volume and an instance's own volumes.
const (
	customVolume    = "custom"
	containerVolume = "container"
	vmVolume        = "virtual-machine"
)

// Module is the cluster module. Add a Module{} to the Modules of your
// [hosaka.cc/virga.Setup], together with an [incusos.Module].
//
// Module implements [module.Module], [module.Observer], [module.Checker],
// [module.Diagnoser], [module.StatusColumns], [module.Differ],
// [module.Seeder], [op.Owner], [op.Power] and [incusos.Rebooter]. Virga calls
// its methods. A module of your own doesn't call them.
type Module struct{}

var (
	_ module.Module        = Module{}
	_ module.Observer      = Module{}
	_ module.Checker       = Module{}
	_ module.Diagnoser     = Module{}
	_ module.StatusColumns = Module{}
	_ module.Differ        = Module{}
	_ module.Seeder        = Module{}
	_ op.Owner             = Module{}
	_ op.Power             = Module{}
)

// Name returns "cluster". It is the key of the module's part in the model, the
// word after virga in the module's commands, and the key of the module's
// section in a topology.
func (Module) Name() string {
	return moduleName
}

// Reads returns the one name "incusos", because the gates of the module's
// operations read the part of the incusos module.
func (Module) Reads() []string {
	return []string{"incusos"}
}

// Seeds returns the parents of the networks in the cluster section of t as the
// interfaces of the node, the same for every node. It returns the zero
// [module.Seeds] for a topology without networks, and for a section that
// [SettingsOf] refuses.
func (Module) Seeds(t *topology.Topology, _ string) module.Seeds {
	s, err := SettingsOf(t)
	if err != nil {
		return module.Seeds{}
	}

	return module.Seeds{Interfaces: s.Parents()}
}

// Differences returns a line for each volume of a pool that has another quota
// than LocalQuota of the pool, on the nodes that InLocal lists. That is also a
// quota where the section has none, and no quota where it has one. IncusOS sets
// a quota only when it creates a volume, so no check fails on it.
func (Module) Differences(c *model.Cluster) []module.Line {
	return quotaDifferences(c)
}

// Observe reads the module's part from the cluster and returns it as a
// *[State]. Virga calls it in each observation, and [State] says what each
// field has.
//
// Observe asks every node of c at the node's own address, all at the same time:
// whether something accepts a connection there, and whether the Incus there
// says that it is clustered. If it isn't, Observe also asks it for its storage
// pools. If c has a cluster, Observe also reads through the cluster. It reads
// the storage pools with their status on each member and the managed networks
// with the parent of each physical one on each member, and then the instances
// of every project, the certificates that the cluster trusts and the volumes of
// each pool. The read of one node, the read of the pools and networks, and the
// read of the other lists have [module.RequestTimeout] each.
//
// kept is the document that the module kept about the cluster, which becomes
// the Kept of the part.
//
// A read that fails is no error. Observe puts the reason into the part, in a
// field such as Unread, and a check reports it. Observe returns an error when
// kept isn't a document of this module, and when ctx ends.
func (Module) Observe(ctx context.Context, t *module.Target, c *model.Cluster, kept json.RawMessage) (any, error) {
	list, err := decodeKept(kept)
	if err != nil {
		return nil, err
	}

	s := emptyLists()
	s.Nodes, s.OwnPools, s.Kept = map[string]Node{}, map[string][]OwnPool{}, list

	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)

	for name, node := range c.Nodes {
		wg.Go(func() {
			n, pools := observeNode(ctx, t.To(c, name), node.Address)

			mu.Lock()
			defer mu.Unlock()

			s.Nodes[name] = n
			if pools != nil {
				s.OwnPools[name] = pools
			}
		})
	}

	if c.Server != nil {
		wg.Go(func() {
			p, nets := observePoolsAndNetworks(ctx, t, c)

			l := observeLists(ctx, t, c, p.Drivers, nets)
			if p.PoolsUnread != "" {
				l.VolumesUnread = "the pools weren't read: " + p.PoolsUnread
			}

			mu.Lock()
			defer mu.Unlock()

			s.Pools, s.PoolStatuses, s.Drivers, s.PoolsUnread = p.Pools, p.PoolStatuses, p.Drivers, p.PoolsUnread
			s.Instances, s.Certificates, s.Unread = l.Instances, l.Certificates, l.Unread
			s.Volumes, s.VolumesUnread = l.Volumes, l.VolumesUnread
			s.PhysicalNetworks, s.NetworkStatuses, s.NetworksUnread = nets.physical, nets.statuses, nets.unread
			s.PhysicalParents, s.ParentsUnread = nets.parents, nets.parentsUnread
		})
	}

	wg.Wait()

	// A cancelled observation is no model, rather than one where nothing answered.
	err = ctx.Err()
	if err != nil {
		return nil, err
	}

	return &s, nil
}

// decodeKept reads what the module kept, nil when it kept nothing.
func decodeKept(doc json.RawMessage) (*Kept, error) {
	if len(doc) == 0 {
		return nil, nil
	}

	var kept Kept

	err := json.Unmarshal(doc, &kept)
	if err != nil {
		return nil, fmt.Errorf("what cluster kept: %w", err)
	}

	return &kept, nil
}

// DecodePart reads the module's part from data, which is the JSON that a saved
// model has under "cluster". It returns the part as a *[State]. It returns an
// error when data has a field that State doesn't have.
func (Module) DecodePart(data []byte) (any, error) {
	var s State

	err := model.UnmarshalStrict(data, &s)
	if err != nil {
		return nil, err
	}

	return &s, nil
}

// Checks returns the two checks that virga status runs and that are commands of
// their own: cluster.healthy, which is [Healthy], and cluster.described, which
// is [Described].
func (Module) Checks() []model.NamedCheck {
	return []model.NamedCheck{
		{
			Name:    "cluster.healthy",
			Check:   Healthy,
			Summary: "Check that every member is online and every storage pool is created with the right source",
			Covers: `The check passes when every member of the Incus cluster has the status Online and every
storage pool has the status Created on every member. Each storage pool of the topology
must also have, on each member, the source that the topology gives it. The source says
where Incus keeps the pool on that member, such as local/data. The check fails when Virga
can't read the cluster's pools, instances or certificates.

It doesn't look at replicated storage, at the overlay network or at whether an instance
runs. The linstor and ovn modules have checks for the first two.`,
		},
		{
			Name:    "cluster.described",
			Check:   Described,
			Summary: "Check that the topology describes the members, their addresses and their storage pools",
			Covers: `The check compares the topology with the cluster. It passes when every member is a node of
the topology, every node is a member and Incus has every pool of the topology. Each member
must also have the storage that the topology gives it. That is an IncusOS pool with the
right drives and type, or a volume in IncusOS's pool local.

On a real cluster each member must have the address of its node. The check doesn't resolve
a host name, so it doesn't compare an address that has one.

It passes over what Virga can't read, and it has nothing to compare on a cluster without a
topology. It doesn't compare the hardware of a node, the quota of a volume or a pool that
the topology doesn't list.`,
		},
	}
}

// Operations returns the operations of the module: [Bootstrap], [Join],
// [Remove], [PowerOff] and [PowerOn]. Each is a command such as virga cluster
// bootstrap.
func (Module) Operations() []op.Definition {
	return []op.Definition{Bootstrap, Join, Remove, PowerOff, PowerOn}
}

// PowerOff returns the intent to run the operation [PowerOff]. virga env stop
// runs it on an environment.
func (Module) PowerOff() op.Intent {
	return PowerOff.With(PowerOffArgs{})
}

// PowerOn returns the intent to run the operation [PowerOn] without
// --all-stopped. virga env start runs it on an environment.
func (Module) PowerOn() op.Intent {
	return PowerOn.With(PowerOnArgs{})
}

// StatusColumns returns the two columns that the module adds to the table of
// virga status. ANSWERS says whether anything answers at the address of the
// node. CLUSTERED says whether the Incus of the node says that it is part of a
// cluster, and it has "-" when that Incus wasn't read.
func (Module) StatusColumns() []module.Column {
	return []module.Column{
		{Header: "ANSWERS", Help: "whether anything answers at the node's address", Value: answers},
		{Header: "CLUSTERED", Help: "whether the node's own Incus says that it is part of a cluster", Value: clustered},
	}
}

func answers(c *model.Cluster, node string) string {
	return yesNo(From(c).Nodes[node].Answers)
}

// clustered is "-" for a node whose Incus wasn't read.
func clustered(c *model.Cluster, node string) string {
	n, ok := From(c).Nodes[node]
	if !ok || n.Unread != "" {
		return "-"
	}

	return yesNo(n.Clustered)
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}

	return "no"
}

// Diagnose asks the Incus of node at the node's own address and returns what it
// found, within [module.RequestTimeout]. Virga calls it when a wait of an
// operation runs out of time.
//
// If the Incus doesn't answer, the one line says why. If it answers and isn't
// clustered, the one line says so. Otherwise the lines have the status of each
// member as this node sees it, the roles of the node, and the status of each
// storage pool on it. They also have its name as a member when that isn't node.
// The last lines come from c: for each pool, why its read on this member
// through the cluster failed.
func (Module) Diagnose(ctx context.Context, t *module.Target, c *model.Cluster, node string) module.Diagnosis {
	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	srv, err := t.To(c, node).Incus(ctx, "https://"+c.Nodes[node].Address)
	if err != nil {
		return module.Diagnosis{Lines: []string{"its Incus doesn't answer: " + module.WhyUnread(ctx, "the read", err)}}
	}

	server, _, err := srv.GetServer()
	if err != nil {
		return module.Diagnosis{Lines: []string{"its Incus doesn't answer: " + module.WhyUnread(ctx, "the read", err)}}
	}

	if !server.Environment.ServerClustered {
		return module.Diagnosis{Lines: []string{"its Incus answers and isn't clustered"}, Answered: true}
	}

	// The model may know the node only by its address, as it knows a real cluster's.
	name := server.Environment.ServerName

	var lines []string
	if name != node {
		lines = append(lines, "is member "+name)
	}

	lines = append(lines, membership(ctx, srv, name)...)
	lines = append(lines, poolStatuses(ctx, srv, name)...)
	lines = append(lines, poolsUnread(c, name)...)

	return module.Diagnosis{Lines: lines, Answered: true}
}

// membership is each member's status as the node sees it, by name, and the node's own roles.
func membership(ctx context.Context, srv incus.InstanceServer, node string) []string {
	members, err := srv.GetClusterMembers()
	if err != nil {
		return []string{"its member list: " + module.WhyUnread(ctx, "the read", err)}
	}

	slices.SortFunc(members, func(a, b api.ClusterMember) int { return strings.Compare(a.ServerName, b.ServerName) })

	var (
		seen  []string
		roles = "none"
	)

	for _, m := range members {
		seen = append(seen, m.ServerName+" "+m.Status)

		if m.ServerName == node && len(m.Roles) > 0 {
			roles = strings.Join(m.Roles, ", ")
		}
	}

	return []string{"sees " + strings.Join(seen, ", "), "its roles: " + roles}
}

// poolStatuses are each pool's status on the node, as its own Incus API says.
func poolStatuses(ctx context.Context, srv incus.InstanceServer, node string) []string {
	names, err := srv.GetStoragePoolNames()
	if err != nil {
		return []string{"its pools: " + module.WhyUnread(ctx, "the read", err)}
	}

	var lines []string

	for _, name := range names {
		p := readPool(ctx, srv.UseTarget(node), name)
		lines = append(lines, fmt.Sprintf("pool %s: %s", name, cmp.Or(p.Unread, p.Status)))
	}

	return lines
}

// poolsUnread is why each pool's read on member through the cluster failed, by pool, as c has it. A model without the module's part has none.
func poolsUnread(c *model.Cluster, member string) []string {
	if !c.HasPart(moduleName) {
		return nil
	}

	pools := From(c).Pools

	var lines []string

	for _, pool := range slices.Sorted(maps.Keys(pools)) {
		unread := pools[pool][member].Unread
		if unread != "" {
			lines = append(lines, fmt.Sprintf("pool %s through the cluster: %s", pool, unread))
		}
	}

	return lines
}

// observeNode probes the node's address, then asks its own GET /1.0 and, when it isn't clustered, its pools, within RequestTimeout. The pools are nil when they weren't read.
func observeNode(ctx context.Context, t *module.Target, address string) (Node, []OwnPool) {
	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	n := probeNode(ctx, address)
	if !n.Answers {
		return n, nil
	}

	srv, err := t.Incus(ctx, "https://"+address)
	if err != nil {
		n.Unread = module.WhyUnread(ctx, "the read", err)

		return n, nil
	}

	n.Clustered = srv.IsClustered()
	if n.Clustered {
		return n, nil
	}

	// The step that needs the pools reads them itself, and says then why it can't.
	pools, _ := readOwnPools(srv)

	return n, pools
}

// readOwnPools lists the pools of srv, a node's own Incus that isn't clustered, by name.
func readOwnPools(srv incus.InstanceServer) ([]OwnPool, error) {
	listed, err := srv.GetStoragePools()
	if err != nil {
		return nil, err
	}

	pools := make([]OwnPool, 0, len(listed))
	for _, pool := range listed {
		pools = append(pools, OwnPool{Name: pool.Name, Driver: pool.Driver, Source: pool.Config["source"], UsedBy: pool.UsedBy})
	}

	slices.SortFunc(pools, func(a, b OwnPool) int { return strings.Compare(a.Name, b.Name) })

	return pools, nil
}

// probeNode reads whether something accepts a connection at address, within DialTimeout, and asks nothing over it.
func probeNode(ctx context.Context, address string) Node {
	conn, err := (&net.Dialer{Timeout: module.DialTimeout}).DialContext(ctx, "tcp", address)
	if err != nil {
		name, _ := module.Unresolved(err)

		return Node{Unread: module.WhyUnread(ctx, "the read", err), Unresolved: name}
	}

	_ = conn.Close()

	return Node{Answers: true}
}

// observePoolsAndNetworks reads each pool's status for the cluster and on each member, its driver, the managed networks and the parents of the physical ones within RequestTimeout. When the pools can't be listed all are empty, and PoolsUnread says why.
func observePoolsAndNetworks(ctx context.Context, t *module.Target, c *model.Cluster) (State, networks) {
	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	srv, s, err := listPools(ctx, t, c)
	if err != nil {
		s = emptyLists()
		s.PoolsUnread = module.WhyUnread(ctx, "the pools' read", err)

		return s, networks{unread: s.PoolsUnread}
	}

	nets := readNetworks(ctx, srv)
	members := slices.Sorted(maps.Keys(c.Members))

	// A member that doesn't answer can hold up the parents until the deadline, which the pools share.
	var wg sync.WaitGroup

	wg.Go(func() { nets.parents, nets.parentsUnread = readParents(ctx, srv, nets.physical, members) })

	s.Pools = readPools(ctx, srv, slices.Sorted(maps.Keys(s.Drivers)), members)

	wg.Wait()

	return s, nets
}

// readNetworks lists the managed networks of the project default, without the parents, which Incus leaves out of the list.
func readNetworks(ctx context.Context, srv incus.InstanceServer) networks {
	all, err := srv.GetNetworks()
	if err != nil {
		return networks{unread: module.WhyUnread(ctx, "the networks' read", err)}
	}

	n := networks{statuses: map[string]string{}}

	for _, network := range all {
		if !network.Managed {
			continue
		}

		n.managed = append(n.managed, network.Name)

		if network.Type == "physical" {
			n.physical = append(n.physical, network.Name)
			n.statuses[network.Name] = network.Status
		}
	}

	slices.Sort(n.physical)

	return n
}

// readParents asks each member for the parent of each of networks in parallel, and gives why for each that it couldn't read.
func readParents(ctx context.Context, srv incus.InstanceServer, networks, members []string) (parents, unread map[string]map[string]string) {
	parents, unread = map[string]map[string]string{}, map[string]map[string]string{}

	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)

	for _, name := range networks {
		for _, member := range members {
			wg.Go(func() {
				network, _, err := srv.UseTarget(member).GetNetwork(name)

				mu.Lock()
				defer mu.Unlock()

				if err != nil {
					setOn(unread, name, member, module.WhyUnread(ctx, "the parent's read", err))
				} else {
					setOn(parents, name, member, network.Config["parent"])
				}
			})
		}
	}

	wg.Wait()

	return parents, unread
}

// setOn gives byNetwork the value of network on member.
func setOn(byNetwork map[string]map[string]string, network, member, value string) {
	if byNetwork[network] == nil {
		byNetwork[network] = map[string]string{}
	}

	byNetwork[network][member] = value
}

// listPools is each pool's driver and its status for the cluster through the cluster's API, with the connection it read them on.
func listPools(ctx context.Context, t *module.Target, c *model.Cluster) (incus.InstanceServer, State, error) {
	srv, err := t.Cluster(ctx, c)
	if err != nil {
		return nil, State{}, err
	}

	server, _, err := srv.GetServer()
	if err != nil {
		return nil, State{}, fmt.Errorf("the storage drivers: %w", err)
	}

	listed, err := srv.GetStoragePools()
	if err != nil {
		return nil, State{}, fmt.Errorf("the storage pools: %w", err)
	}

	statuses := map[string]string{}
	for _, pool := range listed {
		statuses[pool.Name] = pool.Status
	}

	return srv, State{PoolStatuses: statuses, Drivers: driversOf(listed, server.Environment.StorageSupportedDrivers)}, nil
}

// observeLists reads the instances, the certificates and every volume of the pools of drivers within RequestTimeout. When a list other than the volumes' and the projects' fails, all are empty and Unread says why.
func observeLists(ctx context.Context, t *module.Target, c *model.Cluster, drivers map[string]Driver, nets networks) State {
	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	l, err := readLists(ctx, t, c, drivers, nets)
	if err != nil {
		l = emptyLists()
		l.Unread = module.WhyUnread(ctx, "the lists' read", err)
	}

	return l
}

// emptyLists is a part whose lists are empty.
func emptyLists() State {
	return State{Instances: []Instance{}, Pools: map[string]map[string]Pool{}, Drivers: map[string]Driver{}, Volumes: []Volume{}, Certificates: []Certificate{}}
}

// readLists reads the instances of every project, the trust store, every volume of the pools of drivers and the projects of the custom ones, through the cluster's API.
func readLists(ctx context.Context, t *module.Target, c *model.Cluster, drivers map[string]Driver, nets networks) (State, error) {
	srv, err := t.Cluster(ctx, c)
	if err != nil {
		return State{}, err
	}

	all, err := srv.GetInstancesAllProjects(api.InstanceTypeAny)
	if err != nil {
		return State{}, fmt.Errorf("the instances: %w", err)
	}

	certificates, err := readCertificates(srv)
	if err != nil {
		return State{}, err
	}

	volumes, custom, owned, unread := readVolumes(ctx, srv, drivers)

	var volumeProjects map[string]string

	// A lookup finds nothing without a custom volume, whichever project it asks.
	if len(custom) > 0 {
		volumeProjects, err = readVolumeProjects(srv)
		if err != nil {
			unread = append(unread, module.WhyUnread(ctx, "the lists' read", err))
		}
	}

	instances := make([]Instance, 0, len(all))
	for _, i := range all {
		instance := instanceFrom(i)
		instance.Pools = instancePools(i.ExpandedDevices, owned[instanceRef{i.Project, i.Name}])
		instance.FixedBy = fixedBy(i, drivers, nets, custom, volumeProjects)
		instance.Networks = instanceNetworks(i.ExpandedDevices)
		instances = append(instances, instance)
	}

	return State{Instances: instances, Volumes: volumes, VolumesUnread: strings.Join(unread, ", "), Certificates: certificates}, nil
}

// instanceFrom is i as the model has it, without the pools and the devices, which need the cluster's lists.
func instanceFrom(i api.Instance) Instance {
	return Instance{
		Project:             i.Project,
		Name:                i.Name,
		Type:                i.Type,
		Member:              i.Location,
		Status:              i.Status,
		Evacuate:            i.ExpandedConfig["cluster.evacuate"],
		StopPriority:        i.ExpandedConfig["boot.stop.priority"],
		AutostartPriority:   i.ExpandedConfig["boot.autostart.priority"],
		Autostart:           i.ExpandedConfig["boot.autostart"],
		HostShutdownTimeout: i.ExpandedConfig["boot.host_shutdown_timeout"],
		LastUsed:            i.LastUsedAt,
		ConfigUnread:        len(i.Config) == 0 && len(i.ExpandedConfig) == 0,
	}
}

// instancePools are the pools of an instance's disk devices and the pools its own volumes are on, by name and none twice. Incus lists an instance on a member it can't reach without its devices.
func instancePools(devices map[string]map[string]string, owned []string) []string {
	pools := slices.Clone(owned)

	for _, d := range devices {
		if d["type"] == "disk" && d["pool"] != "" {
			pools = append(pools, d["pool"])
		}
	}

	slices.Sort(pools)

	return slices.Compact(pools)
}

// instanceNetworks are the managed networks an instance's NICs name, in order and none twice.
func instanceNetworks(devices map[string]map[string]string) []string {
	var names []string

	for _, d := range devices {
		if d["type"] == "nic" && d["network"] != "" {
			names = append(names, d["network"])
		}
	}

	slices.Sort(names)

	return slices.Compact(names)
}

// driversOf is each pool's driver, by what a server's supported drivers say of it.
func driversOf(pools []api.StoragePool, supported []api.ServerStorageDriverInfo) map[string]Driver {
	drivers := map[string]Driver{}
	for _, p := range pools {
		drivers[p.Name] = driverOf(p.Driver, supported)
	}

	return drivers
}

// driverOf is the driver named name, remote for linstor and when supported, a server's supported drivers, say so, and whether those have it.
func driverOf(name string, supported []api.ServerStorageDriverInfo) Driver {
	// A server leaves linstor out of its supported drivers from LINSTOR's setup until its Incus restarts.
	driver := Driver{Name: name, Remote: name == "linstor"}

	for _, d := range supported {
		if d.Name == name {
			driver.Listed, driver.Remote = true, driver.Remote || d.Remote
		}
	}

	return driver
}

// instanceRef is an instance by project and name, which its own volumes share.
type instanceRef struct {
	project, name string
}

// readVolumes lists every pool's volumes, which Incus answers from its database for every member: the custom volumes of the pools that aren't remote, as a list by pool, project and name and as a map by volumeRef, the pools of each instance's own volumes, and why the lists that failed did.
func readVolumes(ctx context.Context, srv incus.InstanceServer, drivers map[string]Driver) ([]Volume, map[volumeRef]api.StorageVolume, map[instanceRef][]string, []string) {
	volumes := []Volume{}
	custom := map[volumeRef]api.StorageVolume{}
	owned := map[instanceRef][]string{}

	var unread []string

	for _, pool := range slices.Sorted(maps.Keys(drivers)) {
		listed, err := srv.GetStoragePoolVolumesAllProjects(pool)
		if err != nil {
			unread = append(unread, fmt.Sprintf("pool %s: %s", pool, module.WhyUnread(ctx, "the lists' read", err)))

			continue
		}

		for _, v := range listed {
			switch {
			case v.Type == customVolume && !drivers[pool].Remote:
				volumes = append(volumes, Volume{Pool: pool, Project: v.Project, Name: v.Name, Member: v.Location})
				custom[volumeRef{pool, v.Project, v.Location, v.Name}] = v
			case v.Type == containerVolume || v.Type == vmVolume:
				ref := instanceRef{v.Project, v.Name}
				owned[ref] = append(owned[ref], pool)
			}
		}
	}

	slices.SortFunc(volumes, func(a, b Volume) int {
		return cmp.Or(strings.Compare(a.Pool, b.Pool), strings.Compare(a.Project, b.Project), strings.Compare(a.Name, b.Name))
	})

	return volumes, custom, owned, unread
}

// readVolumeProjects maps each project to the one its custom volumes are in, as Incus's StorageVolumeProject has it.
func readVolumeProjects(srv incus.InstanceServer) (map[string]string, error) {
	all, err := srv.GetProjects()
	if err != nil {
		return nil, fmt.Errorf("the projects: %w", err)
	}

	volumeProjects := map[string]string{}

	for _, p := range all {
		volumeProjects[p.Name] = api.ProjectDefaultName
		if util.IsTrue(p.Config["features.storage.volumes"]) {
			volumeProjects[p.Name] = p.Name
		}
	}

	return volumeProjects, nil
}

// readCertificates is the trust store by name, then fingerprint, without the certificates themselves.
func readCertificates(srv incus.InstanceServer) ([]Certificate, error) {
	all, err := srv.GetCertificates()
	if err != nil {
		return nil, fmt.Errorf("the certificates: %w", err)
	}

	certificates := make([]Certificate, 0, len(all))
	for _, c := range all {
		certificates = append(certificates, Certificate{Name: c.Name, Type: c.Type, Fingerprint: c.Fingerprint})
	}

	slices.SortFunc(certificates, func(a, b Certificate) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Fingerprint, b.Fingerprint))
	})

	return certificates, nil
}

// readPools asks each member for each pool in parallel, so a member that doesn't answer holds up only its own entries.
func readPools(ctx context.Context, srv incus.InstanceServer, names, members []string) map[string]map[string]Pool {
	pools := map[string]map[string]Pool{}
	for _, name := range names {
		pools[name] = map[string]Pool{}
	}

	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)

	for _, name := range names {
		for _, member := range members {
			wg.Go(func() {
				p := readPool(ctx, srv.UseTarget(member), name)

				mu.Lock()
				defer mu.Unlock()

				pools[name][member] = p
			})
		}
	}

	wg.Wait()

	return pools
}

// readPool is a pool's status on the member srv targets.
func readPool(ctx context.Context, srv incus.InstanceServer, name string) Pool {
	pool, _, err := srv.GetStoragePool(name)
	if err != nil {
		return Pool{Unread: module.WhyUnread(ctx, "the pool's read", err)}
	}

	return Pool{Status: pool.Status, Source: pool.Config["source"]}
}
