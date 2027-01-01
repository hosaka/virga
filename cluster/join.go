package cluster

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"
	incustls "github.com/lxc/incus/v7/shared/tls"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/topology"
)

// The deadlines of the step that joins a node and of the wait for it to be online with its pools.
const (
	joinDeadline   = 2 * time.Minute
	onlineDeadline = 5 * time.Minute
)

// JoinArgs are the arguments of [Join], which is the command virga cluster
// join. A hook of [Joiner] gets them for each join of a bootstrap too.
type JoinArgs struct {
	// Node is the name of the node that joins, as the topology has it.
	Node string `arg:"node" help:"The node to add, by its name in the topology"`

	// Wipe names the drives that the join erases before it creates their
	// pool, from --wipe. Each value is <node>:<drive>, with the names of
	// the topology. For virga cluster join, the node of each value is Node.
	// In a join of a bootstrap, Wipe has every value that the bootstrap
	// got, so it can name drives of other nodes.
	Wipe []string `flag:"wipe" help:"Erase this drive before its pool is created, given as <node>:<drive>. Can be given more than once"`
}

// Joiner is a module that takes part in a join. Virga calls its hooks for the
// operation [Join] and for each join of [Bootstrap], and [Bootstraps] tells the
// two apart.
//
// Virga calls both hooks while it makes the plan, and c is the model that the
// plan is made from. When the operation is resumed, c is the model from the
// start of the operation, so a node that joined in an earlier run is a member
// of the cluster and not of c.
type Joiner interface {
	// BeforeJoin adds to the plan p what the module does before the node
	// a.Node gets its storage and joins the cluster.
	BeforeJoin(p *plan.Plan, c *model.Cluster, a JoinArgs)

	// AfterJoin adds to the plan p what the module does when a.Node is a
	// member with the status Online and has the storage pools of the
	// cluster. The plan has a wait for that before the entries of
	// AfterJoin. If a storage pool is Pending in the PoolStatuses of the
	// [State], the wait passes over it, so a.Node doesn't have that pool
	// yet.
	AfterJoin(p *plan.Plan, c *model.Cluster, a JoinArgs)
}

// MemberConfigurer is a module that gives a joining node configuration of its
// own. When a node joins, it gives Incus a value for each key that every member
// sets for itself, such as the source of a storage pool.
type MemberConfigurer interface {
	// MemberConfig returns the keys that the node a.Node gives Incus when
	// it joins, each with its value. Virga itself adds the source of each
	// storage pool that the cluster section of the topology lists, if the
	// cluster has the pool. So return the keys of what your module made,
	// such as the source of a pool that it created, or nil when there are
	// none.
	//
	// Virga also adds the parent of each physical network that the section
	// lists, if the network is Created for the cluster. [Join] refuses the
	// node when MemberConfig returns the parent of such a network too, so a
	// network that your module answers for can't be in the section.
	//
	// If the node's own Incus already has a storage pool whose source
	// MemberConfig returns, the join stops. Virga doesn't delete such a pool,
	// because only your module knows what that deletes outside the node.
	//
	// The cluster can also have a pool that is not in that section and
	// whose source no module returns. For such a pool, [Join] adds the
	// source that the members have. It refuses the join when they have no
	// source in common.
	//
	// Virga calls MemberConfig while it makes the plan, and c is the model
	// that the plan is made from.
	MemberConfig(c *model.Cluster, a JoinArgs) []api.ClusterMemberConfigKey
}

// DriveOwner is a module that has IncusOS pools of its own on the drives of a
// node. [Join] and [Bootstrap] accept a value of --wipe only when it names a
// drive that a pool is on, so they ask each DriveOwner for its drives.
//
// The cluster module erases only the drives of its own pools. A DriveOwner
// erases the drives of its pools itself, before it creates the pool. It finds
// the values of --wipe in the Wipe of [JoinArgs] and of [BootstrapArgs].
//
// A module can also refuse a value of --wipe through [WipeRefuser].
type DriveOwner interface {
	// OwnDrives returns the drives of node that the pools of the module are
	// on, by their names in the topology.
	//
	// Virga calls OwnDrives only when --wipe has a value, once for each
	// value. It does so while it makes the plan, and again when it judges
	// the first gate of the operation. c is the model that the plan is made
	// from, and then the model that the gate judges.
	//
	// If OwnDrives returns an error, the first gate of the operation fails
	// with that error. If it does so while Virga makes the plan, the plan
	// has no step, and the gate fails with that error on every model. When
	// the operation is resumed, Virga then adds to the error how the user
	// can go on.
	OwnDrives(c *model.Cluster, node string) ([]string, error)
}

// WipeRefuser is a module that refuses a value of --wipe in a join or a
// bootstrap, for a drive that another command erases. [Join] and [Bootstrap]
// ask each WipeRefuser before they look for a pool on the drive, so the user
// reads the error of the module and not that no pool is on the drive.
type WipeRefuser interface {
	// RefuseWipe returns an error when the operation must not take
	// --wipe <node>:<drive>, and nil for every other drive. node is a node
	// of the topology. drive is the name that the user gave, and node can
	// lack a drive of that name.
	//
	// Virga calls RefuseWipe only when --wipe has a value, once for each
	// value. It does so while it makes the plan, and again when it judges
	// the first gate of the operation. c is the model that the plan is made
	// from, and then the model that the gate judges. When the operation is
	// resumed, these are two different models. Virga makes the plan from
	// the model that it recorded when the operation started, and the gate
	// judges a new one.
	//
	// If RefuseWipe returns an error, the first gate of the operation fails
	// with that error. If it does so while Virga makes the plan, the plan
	// has no step, and the gate fails with that error on every model. When
	// the operation is resumed, Virga then adds to the error how the user
	// can go on.
	RefuseWipe(c *model.Cluster, node, drive string) error
}

// takesPartInJoin reports whether m implements one of a join's hooks.
func takesPartInJoin(m module.Module) bool {
	_, joins := m.(Joiner)
	_, configures := m.(MemberConfigurer)
	_, owns := m.(DriveOwner)
	_, refuses := m.(WipeRefuser)

	return joins || configures || owns || refuses
}

// Join is the operation behind virga cluster join. It adds one installed node
// of the topology to the cluster.
//
// Its plan has these parts, in this order:
//
//   - A step deletes what an earlier join left: each server certificate in the
//     cluster under the name of the node, and the storage pools in the node's own
//     Incus that are in the way of the join, as said below.
//   - Virga calls [Joiner.BeforeJoin] of each module.
//   - The node gets its storage and joins, with the keys below.
//   - Virga waits until the node is a member with the status Online and has the
//     storage pools of the cluster, and then calls [Joiner.AfterJoin] of each
//     module.
//   - Virga waits until every member reaches every other member. It leaves out
//     a member that was off when the plan was made.
//
// When the node joins, it gives Incus these keys:
//
//   - For each storage pool that the cluster section of the topology lists and
//     the cluster has, the source that the topology gives the pool on the node.
//   - The keys that [MemberConfigurer.MemberConfig] of each module returns.
//   - For each other storage pool that the cluster has, the source that the
//     members with the status Online have in common.
//   - For each physical network that the cluster section of the topology lists,
//     the parent that the section gives it, if the network is Created in the
//     NetworkStatuses of the [State].
//
// A storage pool in the node's own Incus is in the way of the join when it has
// the name of a pool whose source Virga itself gives. Those are the pools of the
// first and the third kind of keys above. The step deletes each such pool with
// everything under it, whatever source it has. The step leaves every other pool
// alone. It asks a member for the pools of the cluster when it runs, and leaves a
// pool alone that the member lists as Pending or doesn't list. If the node is a
// member already, the step deletes nothing.
//
// In each of these cases the join stops and the step deletes no pool:
//
//   - Something uses one of the pools that are in the way.
//   - One of them has a remote driver, such as ceph. Its deletion can delete
//     what the cluster has outside the node.
//   - One of them has a driver that a member doesn't list, so Virga can't tell
//     whether it is remote. The step asks the member when it runs.
//   - The node has a pool whose source a module returns.
//
// Join refuses the node when the cluster has a physical network whose parent
// neither the section nor a module gives, and when a member with the status
// Online has another parent than the section. It passes over a network that
// isn't Created, and the node doesn't get that network.
//
// If a storage pool is Pending in the PoolStatuses of the [State], the cluster
// doesn't have the pool yet. Virga itself then adds no source for the pool, and
// the join doesn't wait for it.
//
// Join.With(JoinArgs{Node: "node-3"}) returns the intent to run the operation,
// for a test.
var Join = op.New(joinSpec)

// joinSpec is what declares Join: its help and its plan.
var joinSpec = op.Spec[JoinArgs]{
	Name:    "join",
	Summary: "Add an installed node to the cluster",
	Description: `Add an installed node to the cluster, either a new one or one that you installed again
after it was lost. No drive is erased unless you name it with --wipe.

The node joins under its name in the topology. If the cluster still has the lost member
of that name, remove it first with virga cluster remove. If an earlier join left a
server certificate under the name, Virga deletes it.

A join that failed can also leave storage pools in the node's own Incus, and they block
the next join. Virga deletes each pool there that has the name of a pool that the join
creates, with everything under it. It stops instead if something uses such a pool, if the
pool belongs to another module, such as linstor, or if the pool is on shared storage, such
as Ceph. It also stops if it can't tell whether the storage is shared.

The node gets its storage, then it joins. For each storage pool that the cluster has, the
join gives the node a source, which says where the pool is on that node. If Incus lists a
pool as Pending, the cluster doesn't have it yet. Virga then adds no source for the pool,
and the join doesn't wait for it.

The join ends when every member can reach every other member. It doesn't wait for a member
that was down already when Virga made the plan.`,
	Examples:  []string{"virga cluster join node-3", "virga cluster join node-3 --wipe node-3:data"},
	Plan:      planJoin,
	TakesPart: takesPartInJoin,
}

// planJoin joins a.Node to the cluster, reached at its members that are online, then waits until every member that isn't off reaches the others.
func planJoin(p *plan.Plan, c *model.Cluster, a JoinArgs) {
	s, ok := topologyGate(p, c, "join", []string{a.Node}, a.Wipe, a.Node)
	if !ok {
		return
	}

	p.Gate("the cluster is formed", formed)
	p.Gate(fmt.Sprintf("node %s can join", a.Node), joinable(a.Node))
	p.Gate("release of "+a.Node, releaseOf(a.Node))
	p.Gate("sources of the pools", onlineSources)

	// The join sends what the model of the plan has, which on a resume is the recorded one, so the next two gates judge that and no newer model.
	outside, err := outsidePools(p, c, s.settings, a)
	if len(outside) > 0 || err != nil {
		p.Gate("sources of the pools outside the topology", func(*model.Cluster) error { return err })
	}

	ofModules, _ := modulesConfig(p, c, a)
	networksErr := networksGate(s.settings, ofModules)(c)
	p.Gate("networks of the cluster", func(*model.Cluster) error { return networksErr })

	incusos.StorageGates(p, c, a.Node, s.pools(c, a.Node))

	p.Summary(fmt.Sprintf("joins %s to the cluster of %s", a.Node, strings.Join(slices.DeleteFunc(slices.Sorted(maps.Keys(c.Members)), func(name string) bool { return name == a.Node }), ", ")))

	for _, pool := range slices.Sorted(maps.Keys(From(c).Pools)) {
		if !clusterHas(c, pool) {
			p.Note(pendingPool(pool, a.Node))
		}
	}

	for _, network := range From(c).PhysicalNetworks {
		status := networkStatus(From(c), network)
		if status != api.NetworkStatusCreated {
			p.Note(pendingNetwork(network, status, a.Node))
		}
	}

	pools := slices.DeleteFunc(slices.Clone(s.settings.Pools), func(pool PoolSettings) bool { return !clusterHas(c, pool.Name) })
	joinEntries(p, c, s, a, onlineMembers(c), pools, outside, networkAnswers(c, s.settings))

	off := offBeside(c, a.Node)
	for _, member := range off {
		p.Note(leftOut(member, c.Members[member].Status))
	}

	p.Wait(joinedWait(a.Node, off))

	p.Post(a.Node+" is an online member", MemberIs(a.Node, Online))
	p.Post("every pool is created on "+a.Node, poolsJoinedOn(a.Node))
}

// joinEntries adds the entries that join a.Node to the cluster, reached at the first of members that answers. The node gives its source for each of pools, which the section lists, the keys outside for the others, and the keys networks.
func joinEntries(p *plan.Plan, c *model.Cluster, s scope, a JoinArgs, members []string, pools []PoolSettings, outside, networks []api.ClusterMemberConfigKey) {
	if c.Nodes[a.Node].OwnCertificate != "" {
		p.Note(presents(a.Node, c.Nodes[a.Node]))
	}

	addClearStep(p, c, a, members, pools, outside)

	for _, h := range plan.Hooks[Joiner](p) {
		h.BeforeJoin(p, c, a)
	}

	incusos.StorageSteps(p, c, a.Node, s.pools(c, a.Node), s.wipe[a.Node])
	p.Step(joinStep(c, a.Node, members, memberConfig(p, c, s.settings, a, pools, outside, networks)))
	p.Wait(plan.Wait{
		Name:     a.Node + " is online with its pools",
		Check:    every(MemberIs(a.Node, Online), poolsJoinedOn(a.Node)),
		Deadline: onlineDeadline,
	})

	for _, h := range plan.Hooks[Joiner](p) {
		h.AfterJoin(p, c, a)
	}
}

// offBeside are the members of c beside node that are off, by name: Offline, or under maintenance with nothing answering at their address.
func offBeside(c *model.Cluster, node string) []string {
	var off []string

	for _, name := range slices.Sorted(maps.Keys(c.Members)) {
		status := c.Members[name].Status
		dead := slices.Contains(maintenance, status) && !From(c).Nodes[name].Answers

		if name != node && (status == Offline || dead) {
			off = append(off, name)
		}
	}

	return off
}

// pendingPool says that node's join passes over pool, which is Pending for the cluster.
func pendingPool(pool, node string) string {
	return fmt.Sprintf("pool %s is Pending for the cluster, so %s doesn't get it. Somebody must define %s on %s before the pool is created", pool, node, pool, node)
}

// leftOut says that a join's last wait leaves out member, which is off with status.
func leftOut(member string, status model.MemberStatus) string {
	why := string(status)
	if status != Offline {
		why += " and doesn't answer"
	}

	return fmt.Sprintf("%s is %s, so the join doesn't wait until it and the others reach each other", member, why)
}

// joinedWait is the wait that ends node's join: every member but those of off reaches the others. Its failure says how to go on with the join's work done.
func joinedWait(node string, off []string) plan.Wait {
	w := plan.PeersWait(off...)
	w.OnFailure = func(report error) string { return joinedAlready(node, module.Unreached(report)) }

	return w
}

// joinedAlready says that node is a member already, that the members unreached don't reach the others, and the two ways to go on.
func joinedAlready(node string, unreached []string) string {
	const ways = "the operation, or abandon it, which loses nothing since the join's work is done"

	switch len(unreached) {
	case 0:
		return fmt.Sprintf("%s is a member already. Once every member reaches the others, resume %s", node, ways)
	case 1:
		return fmt.Sprintf("%s is a member already, and %s doesn't reach the others. Bring %s back and resume %s", node, unreached[0], unreached[0], ways)
	default:
		return fmt.Sprintf("%s is a member already, and %s don't reach every other member. Bring them back and resume %s", node, Enumerated(unreached), ways)
	}
}

// Enumerated returns names as one text for a sentence, such as "node-1, node-2
// and node-3". One name returns as it is. names must have at least one name,
// and Enumerated panics when it has none.
func Enumerated(names []string) string {
	last := len(names) - 1
	if last == 0 {
		return names[0]
	}

	return strings.Join(names[:last], ", ") + " and " + names[last]
}

// presents says which certificate of its own node is held to, n what the model has of it.
func presents(node string, n model.Node) string {
	fingerprint, err := incustls.CertFingerprintStr(n.OwnCertificate)
	if err != nil {
		fingerprint = fmt.Sprintf("that can't be read, %v", err)
	}

	return fmt.Sprintf("%s at %s presents the certificate %s, which nothing has verified", node, n.Address, fingerprint)
}

// addClearStep adds the clear step of a.Node's join, where the cluster module answers for pools and for those of the keys outside, and a caution of the pools that the step deletes.
func addClearStep(p *plan.Plan, c *model.Cluster, a JoinArgs, members []string, pools []PoolSettings, outside []api.ClusterMemberConfigKey) {
	var own []string
	for _, pool := range pools {
		own = append(own, pool.Name)
	}

	for _, key := range outside {
		own = append(own, key.Name)
	}

	_, byModule := modulesConfig(p, c, a)
	step := clearStep(c, a.Node, members, own, byModule)
	known, more := namedByModel(c, a.Node, own, byModule)

	// On a resume c is older than the failed join, which can have left pools that c lacks.
	if p.Resumed() {
		known, more, step.Say = nil, true, clearSays(a.Node, nil)
	}

	_, member := c.Members[a.Node]
	if !member && !p.Finished(joinName(a.Node)) && (len(known) > 0 || more) {
		p.Caution(clearCaution(a.Node, known))
	}

	p.Step(step)
}

// namedByModel are the names of the pools that the clear step of node deletes as far as c can tell, and without one whether the step can still delete a pool.
func namedByModel(c *model.Cluster, node string, own []string, byModule map[string]string) (known []string, more bool) {
	s := From(c)

	pools, read := s.OwnPools[node]
	if !read {
		return nil, true
	}

	byName := map[string]Driver{}
	for _, d := range s.Drivers {
		byName[d.Name] = d
	}

	inModel := func(name string) Driver {
		d, ok := byName[name]
		if !ok {
			return driverOf(name, nil)
		}

		return d
	}

	known, err := inTheWay(node, pools, own, byModule, inModel)
	if err == nil {
		return known, false
	}

	// The member that the step asks can list a driver that c can't tell.
	possible, _ := inTheWay(node, pools, own, byModule, func(name string) Driver {
		d := inModel(name)
		d.Listed = true

		return d
	})

	return nil, len(possible) > 0
}

// clearStep deletes what an earlier join left of node, unless node is a member: the server certificates named node in the trust store, then the pools in node's own Incus that are in the join's way. own are the pools that the cluster module itself answers the join for, and byModule names the module that answers for a pool.
func clearStep(c *model.Cluster, node string, members, own []string, byModule map[string]string) plan.Step {
	address := c.Nodes[node].Address
	known, _ := namedByModel(c, node, own, byModule)

	return plan.Step{
		Name: "clear what an earlier join left of " + node,
		Say:  clearSays(node, known),
		Do: func(ctx context.Context, a *plan.Action) error {
			srv, _, err := reach(ctx, a.Target, members)
			if err != nil {
				return err
			}

			current, err := srv.GetClusterMembers()
			if err != nil {
				return answered(nil, err)
			}

			if slices.ContainsFunc(current, func(m api.ClusterMember) bool { return m.ServerName == node }) {
				return nil
			}

			server, _, err := srv.GetServer()
			if err != nil {
				return answered(nil, err)
			}

			inCluster, err := poolsInCluster(srv, own)
			if err != nil {
				return err
			}

			err = clearCertificates(srv, node, a.Say)
			if err != nil {
				return err
			}

			joining, _, err := reach(ctx, a.To(c, node), []string{address})
			if err != nil {
				return err
			}

			listed := func(name string) Driver { return driverOf(name, server.Environment.StorageSupportedDrivers) }

			return clearPools(joining, node, inCluster, byModule, listed, a.Say)
		},
		Done: func(c *model.Cluster) error {
			err := noLeftover(node)(c)
			if err != nil {
				return err
			}

			return noPoolInTheWay(node, own, byModule)(c)
		},
	}
}

// noShared ends what Virga says of the pools that a clear step deletes when it can't name them.
const noShared = ". No pool on shared storage is deleted"

// clearSays is what the clear step of node says, with pools, the names of those that it deletes as far as the model has them.
func clearSays(node string, pools []string) string {
	under := "the pool"
	if len(pools) > 1 {
		under = "the pools"
	}

	if len(pools) == 0 {
		under += noShared
	}

	return fmt.Sprintf("delete the server certificates named %s that an earlier join left in the cluster's trust store, with DELETE /1.0/certificates/<fingerprint>, and %s, with DELETE /1.0/storage-pools/<pool>. That destroys what is under %s", node, poolsToClear(node, pools), under)
}

// clearCaution is the caution of a plan whose clear step deletes pools in node's own Incus, named as far as the model has them.
func clearCaution(node string, pools []string) string {
	caution := fmt.Sprintf("deletes %s, which destroys the data there", poolsToClear(node, pools))
	if len(pools) == 0 {
		caution += noShared
	}

	return caution
}

// poolsToClear names pools in node's own Incus, or the kind of pool that the clear step deletes there when pools has none.
func poolsToClear(node string, pools []string) string {
	if len(pools) == 0 {
		return fmt.Sprintf("each unused pool in %s's own Incus that the cluster module answers the join for", node)
	}

	return fmt.Sprintf("%s in %s's own Incus", poolsNamed(pools), node)
}

// poolsNamed names pools in a sentence, such as "the pools data and fast".
func poolsNamed(pools []string) string {
	if len(pools) == 1 {
		return "the pool " + pools[0]
	}

	return "the pools " + Enumerated(pools)
}

// clearCertificates deletes the server certificates named node in the trust store of srv, and says each.
func clearCertificates(srv incus.InstanceServer, node string, say func(text string)) error {
	certificates, err := srv.GetCertificates()
	if err != nil {
		return answered(nil, err)
	}

	for _, cert := range certificates {
		if cert.Type != api.CertificateTypeServer || cert.Name != node {
			continue
		}

		err = srv.DeleteCertificate(cert.Fingerprint)
		if err != nil {
			return answered(nil, err)
		}

		say(fmt.Sprintf("deleted the server certificate %s named %s", cert.Fingerprint, node))
	}

	return nil
}

// poolsInCluster are those of own that the cluster has by what srv, a member, lists now. The model of the plan can be older, or lack the pools' statuses.
func poolsInCluster(srv incus.InstanceServer, own []string) ([]string, error) {
	listed, err := srv.GetStoragePools()
	if err != nil {
		return nil, answered(nil, err)
	}

	lacks := func(name string) bool {
		return !slices.ContainsFunc(listed, func(pool api.StoragePool) bool { return pool.Name == name && hasPool(pool.Status) })
	}

	return slices.DeleteFunc(slices.Clone(own), lacks), nil
}

// clearPools deletes the pools of srv, node's own Incus, that are in the join's way, judged by driver, and says each. It deletes none when one of them must stay.
func clearPools(srv incus.InstanceServer, node string, own []string, byModule map[string]string, driver func(name string) Driver, say func(text string)) error {
	// A clustered Incus deletes a pool on every member of its cluster.
	if srv.IsClustered() {
		return plan.Final(inAnotherCluster(node))
	}

	pools, err := readOwnPools(srv)
	if err != nil {
		return answered(nil, err)
	}

	names, err := inTheWay(node, pools, own, byModule, driver)
	if err != nil {
		return plan.Final(err)
	}

	for _, name := range names {
		err = srv.DeleteStoragePool(name)
		if err != nil {
			return answered(nil, err)
		}

		say(fmt.Sprintf("deleted the pool %s in %s's own Incus", name, node))
	}

	return nil
}

// inTheWay are the names of the pools to delete among pools, which are in node's own Incus: each that own has, byModule lacks, is on no shared storage by what driver tells, and nothing uses. It fails, without a name, with each pool that byModule has and each other one of own that must stay.
func inTheWay(node string, pools []OwnPool, own []string, byModule map[string]string, driver func(name string) Driver) ([]string, error) {
	var (
		names []string
		errs  []error
	)

	for _, pool := range pools {
		answering, ofModule := byModule[pool.Name]
		if !ofModule && !slices.Contains(own, pool.Name) {
			continue
		}

		shared := notShared(node, pool, driver(pool.Driver))

		switch {
		case ofModule:
			errs = append(errs, fmt.Errorf("%s's own Incus has the pool %s, which the %s module answers the join for. Virga doesn't delete it, since that can delete what the cluster has outside %s. Install %s again", node, pool.Name, answering, node, node))
		case shared != nil:
			errs = append(errs, shared)
		case len(pool.UsedBy) > 0:
			errs = append(errs, poolInUse(node, pool))
		default:
			names = append(names, pool.Name)
		}
	}

	err := join(errs)
	if err != nil {
		return nil, err
	}

	return names, nil
}

// notShared holds when Incus lists d, the driver of pool, as one that isn't remote, so the deletion of pool stays on node.
func notShared(node string, pool OwnPool, d Driver) error {
	switch {
	case d.Remote:
		return fmt.Errorf("%s's own Incus has the pool %s, which has the driver %s. Virga doesn't delete it, since that can delete what the cluster has outside %s. Install %s again", node, pool.Name, pool.Driver, node, node)
	case !d.Listed:
		return fmt.Errorf("%s's own Incus has the pool %s, which has the driver %s, and Virga can't tell whether its deletion stays on %s. Install %s again", node, pool.Name, pool.Driver, node, node)
	}

	return nil
}

// poolInUse says what uses pool in node's own Incus, and the two ways to go on.
func poolInUse(node string, pool OwnPool) error {
	users, several := usersOf(pool.UsedBy)

	use, them := "uses", "it"
	if several {
		use, them = "use", "them"
	}

	return fmt.Errorf("%s's own Incus has the pool %s, which %s %s. The join can't create the cluster's pool %s over it. Delete %s on %s, or install the node again", node, pool.Name, users, use, pool.Name, them, node)
}

// usersOf names what usedBy has the URLs of, such as "the instance web and 2 volumes", and says whether that is more than one. usedBy has at least one.
func usersOf(usedBy []string) (names string, several bool) {
	byKind := map[string][]string{}

	for _, ref := range usedBy {
		kind, name := userOf(ref)
		if !slices.Contains(byKind[kind], name) {
			byKind[kind] = append(byKind[kind], name)
		}
	}

	var users []string

	for _, kind := range slices.Sorted(maps.Keys(byKind)) {
		of := byKind[kind]
		if len(of) == 1 {
			users = append(users, "the "+kind+" "+of[0])
		} else {
			users = append(users, fmt.Sprintf("%d %ss", len(of), kind))
		}

		several = several || len(of) > 1
	}

	return Enumerated(users), several || len(users) > 1
}

// userOf is the kind and the name of what ref is the URL of, with its project unless that is default. A snapshot is what it was taken of.
func userOf(ref string) (kind, name string) {
	u, err := url.Parse(ref)
	if err != nil {
		return "resource", ref
	}

	// A volume is at storage-pools/<pool>/volumes/<type>/<name>, a bucket at storage-pools/<pool>/buckets/<name>, and the others at <kind>s/<name>.
	parts := strings.Split(strings.TrimPrefix(u.Path, "/1.0/"), "/")

	switch {
	case len(parts) > 4 && parts[2] == "volumes":
		kind, name = "volume", parts[4]
	case len(parts) > 3 && parts[2] == "buckets":
		kind, name = "bucket", parts[3]
	case len(parts) > 1:
		kind, name = strings.TrimSuffix(parts[0], "s"), parts[1]
	default:
		return "resource", ref
	}

	project := u.Query().Get("project")
	if project != "" {
		name = project + "/" + name
	}

	return kind, name
}

// noPoolInTheWay holds when node is a member or its own Incus has no pool that byModule has and none of own that the cluster has. Each of own counts as one that the cluster has while the cluster's pools weren't read.
func noPoolInTheWay(node string, own []string, byModule map[string]string) model.Check {
	return func(c *model.Cluster) error {
		_, member := c.Members[node]
		if member {
			return nil
		}

		s := From(c)

		pools, read := s.OwnPools[node]
		if !read {
			return fmt.Errorf("the pools in %s's own Incus weren't read", node)
		}

		var names []string

		for _, pool := range pools {
			_, ofModule := byModule[pool.Name]
			inCluster := clusterHas(c, pool.Name) || s.PoolsUnread != ""

			if ofModule || inCluster && slices.Contains(own, pool.Name) {
				names = append(names, pool.Name)
			}
		}

		if len(names) > 0 {
			return fmt.Errorf("%s's own Incus has %s", node, poolsNamed(names))
		}

		return nil
	}
}

// noLeftover holds when node is a member or the trust store has no server certificate named node.
func noLeftover(node string) model.Check {
	return func(c *model.Cluster) error {
		_, member := c.Members[node]
		s := From(c)
		err := formed(c)

		switch {
		case member:
			return nil
		case err != nil:
			return err
		case s.Unread != "":
			return fmt.Errorf("the cluster's trust store wasn't read: %s", s.Unread)
		}

		var leftover []string

		for _, cert := range s.Certificates {
			if cert.Type == api.CertificateTypeServer && cert.Name == node {
				leftover = append(leftover, cert.Fingerprint)
			}
		}

		if len(leftover) > 0 {
			return fmt.Errorf("the trust store has the server certificate %s named %s", strings.Join(leftover, ", "), node)
		}

		return nil
	}
}

// joinName is the name of the step that joins node.
func joinName(node string) string {
	return "join " + node
}

// joinStep asks the cluster for a join token for node and joins node with it and its own config. The token lives in Do alone.
func joinStep(c *model.Cluster, node string, members []string, config []api.ClusterMemberConfigKey) plan.Step {
	address := c.Nodes[node].Address

	return plan.Step{
		Name: joinName(node),
		Say:  fmt.Sprintf("ask the cluster for a join token for %s with POST /1.0/cluster/members, then join the node at %s with it, as member %s, with PUT /1.0/cluster", node, address, node),
		Do: func(ctx context.Context, a *plan.Action) error {
			srv, at, err := reach(ctx, a.Target, members)
			if err != nil {
				return err
			}

			server, _, err := srv.GetServer()
			if err != nil {
				return answered(nil, err)
			}

			joining, _, err := reach(ctx, a.To(c, node), []string{address})
			if err != nil {
				return err
			}

			o, err := srv.CreateClusterMember(api.ClusterMembersPost{ServerName: node})
			if err != nil {
				return answered(o, err)
			}

			given := o.Get()

			token, err := given.ToClusterJoinToken()
			if err != nil {
				return plan.Final(fmt.Errorf("the join token the cluster gave: %w", err))
			}

			o, err = joining.UpdateCluster(api.ClusterPut{
				Cluster:            api.Cluster{ServerName: node, Enabled: true, MemberConfig: config},
				ClusterAddress:     at,
				ClusterCertificate: server.Environment.Certificate,
				ServerAddress:      address,
				ClusterToken:       token.String(),
			}, "")
			if err != nil {
				return answered(o, err)
			}

			return wait(ctx, o, joinDeadline)
		},
		Done:     isMember(node),
		Deadline: joinDeadline,
	}
}

// memberConfig is the joining member's own source for each of pools, as s gives it, then what the modules of p answer for it, then the keys outside, then the keys networks.
func memberConfig(p *plan.Plan, c *model.Cluster, s Settings, a JoinArgs, pools []PoolSettings, outside, networks []api.ClusterMemberConfigKey) []api.ClusterMemberConfigKey {
	config := make([]api.ClusterMemberConfigKey, len(pools))
	for i, pool := range pools {
		source, _ := s.Source(pool.Name, a.Node)
		config[i] = sourceKey(pool.Name, source)
	}

	ofModules, _ := modulesConfig(p, c, a)

	return slices.Concat(config, ofModules, outside, networks)
}

// modulesConfig is what the modules of p answer for a.Node's own config, in their order, and by pool the name of the module that gives its source.
func modulesConfig(p *plan.Plan, c *model.Cluster, a JoinArgs) ([]api.ClusterMemberConfigKey, map[string]string) {
	var config []api.ClusterMemberConfigKey

	byModule := map[string]string{}

	for _, h := range plan.Hooks[interface {
		module.Module
		MemberConfigurer
	}](p) {
		keys := h.MemberConfig(c, a)
		config = append(config, keys...)

		for _, k := range keys {
			if k.Entity == "storage-pool" && k.Key == "source" {
				byModule[k.Name] = h.Name()
			}
		}
	}

	return config, byModule
}

// sourceKey is the key that gives a joining member source for the pool named pool.
func sourceKey(pool, source string) api.ClusterMemberConfigKey {
	return api.ClusterMemberConfigKey{Entity: "storage-pool", Name: pool, Key: "source", Value: source}
}

// outsidePools are the keys that give a.Node the members' source of each pool that c's cluster has, s lacks and no module of p answers for. It fails with every pool that has no such source.
func outsidePools(p *plan.Plan, c *model.Cluster, s Settings, a JoinArgs) ([]api.ClusterMemberConfigKey, error) {
	state := From(c)

	err := poolsRead(state)
	if err != nil {
		return nil, err
	}

	var (
		keys []api.ClusterMemberConfigKey
		errs []error
	)

	_, byModule := modulesConfig(p, c, a)

	for _, pool := range slices.Sorted(maps.Keys(state.Pools)) {
		_, listed := s.Source(pool, a.Node)
		_, ofModule := byModule[pool]

		if listed || ofModule || !clusterHas(c, pool) {
			continue
		}

		source, err := commonSource(c, pool, a.Node)
		if err == nil {
			err = unusedBySection(s, pool, source, a.Node)
		}

		keys = append(keys, sourceKey(pool, source))
		errs = append(errs, err)
	}

	err = join(errs)
	if err != nil {
		return nil, err
	}

	return keys, nil
}

// commonSource is the source that every member of c that is Online has for the pool named pool, node left out.
func commonSource(c *model.Cluster, pool, node string) (string, error) {
	members := From(c).Pools[pool]
	first := "" // the first member that was read

	for _, member := range slices.Sorted(maps.Keys(members)) {
		p := members[member]

		switch {
		case member == node || c.Members[member].Status != Online:
			continue
		case p.Unread != "":
			return "", unreadOn(pool, member, p)
		case first == "":
			first = member
		case p.Source != members[first].Source:
			return "", fmt.Errorf("pool %s has %s on %s and %s on %s, and the cluster section of the topology doesn't list it. %s", pool, theSource(members[first].Source), first, cmp.Or(p.Source, "none"), member, wayOut(pool, "Add the pool to the section, with the storage it has on each node"))
		}
	}

	switch {
	case first == "":
		return "", fmt.Errorf("pool %s isn't in the cluster section of the topology, and no member that is Online gave its source", pool)
	case members[first].Source == "":
		return "", fmt.Errorf("pool %s isn't in the cluster section of the topology, and the members that are Online have no source for it. %s", pool, wayOut(pool, "Add the pool to the section, or let a module answer the join for it"))
	}

	return members[first].Source, nil
}

// wayOut is how the pool named pool gets a source at a join: as bySection says, or by a module alone for the name that the section refuses.
func wayOut(pool, bySection string) string {
	if pool == localPool {
		return fmt.Sprintf("The section can't list a pool named %s, so a module has to answer the join for it", localPool)
	}

	return bySection
}

// theSource names source in a sentence, and says so when it is empty.
func theSource(source string) string {
	if source == "" {
		return "no source"
	}

	return "the source " + source
}

// unusedBySection holds when s puts no pool of its own at source on node, where the pool named pool is.
func unusedBySection(s Settings, pool, source, node string) error {
	for _, own := range s.Pools {
		at, _ := s.Source(own.Name, node)
		if at == source {
			return fmt.Errorf("pool %s has the source %s, which is where the topology puts pool %s on %s. Give one of them another name", pool, source, own.Name, node)
		}
	}

	return nil
}

// clusterHas says whether c's cluster has the Incus pool named pool. A pool without a status for the cluster, as an earlier Virga recorded it, counts as one that the cluster has.
func clusterHas(c *model.Cluster, pool string) bool {
	s := From(c)
	_, ok := s.Pools[pool]

	return ok && hasPool(s.PoolStatuses[pool])
}

// hasPool says whether a cluster has a pool that it lists with status, as Incus judges it at a join.
func hasPool(status string) bool {
	return status != api.StoragePoolStatusPending
}

// poolsJoinedOn is PoolsCreatedOn(member) over the pools that the cluster has in the model it judges.
func poolsJoinedOn(member string) model.Check {
	return createdOn(member, clusterHas)
}

// onlineSources is PoolSources over the members that are Online, whose pools must have been read.
func onlineSources(c *model.Cluster) error {
	err := poolsRead(From(c))
	if err != nil {
		return err
	}

	return compareSources(c, func(member string, _ Pool) bool { return c.Members[member].Status == Online })
}

// formed holds when the cluster is formed and its members were read.
var formed model.Check = func(c *model.Cluster) error {
	_, err := c.MemberNames()

	return err
}

// joinable holds when node is ready and its Incus answers, clustered exactly when it is a member of c's cluster.
func joinable(node string) model.Check {
	return func(c *model.Cluster) error {
		err := answering(c, node)
		if err != nil {
			return err
		}

		_, member := c.Members[node]
		clustered := From(c).Nodes[node].Clustered
		err = formed(c)

		switch {
		case errors.Is(err, model.ErrMembersUnread):
			return err
		case member && !clustered:
			return fmt.Errorf("member %s is still in the cluster and node %s isn't part of it. Remove the old member first, virga cluster remove %s", node, node, node)
		case clustered && !member:
			return inAnotherCluster(node)
		}

		return nil
	}
}

// inAnotherCluster says that node's own Incus is clustered while the cluster has no member node.
func inAnotherCluster(node string) error {
	return fmt.Errorf("%s already belongs to another cluster", node)
}

// answering holds when node's IncusOS was read and is ready, and its Incus answers.
func answering(c *model.Cluster, node string) error {
	err := incusos.NodeReady(node)(c)
	if err != nil {
		return err
	}

	return incusAnswers(c, node)
}

// incusAnswers holds when node's own Incus answers at its address.
func incusAnswers(c *model.Cluster, node string) error {
	err := answersAtAddress(c, node)
	if err != nil {
		return err
	}

	unread := From(c).Nodes[node].Unread
	if unread != "" {
		return fmt.Errorf("%s's Incus doesn't answer: %s", node, unread)
	}

	return nil
}

// releaseOf holds when the members were read and node runs the release of each whose IncusOS was read. While node is still to join, each that is Online has to be read.
func releaseOf(node string) model.Check {
	return func(c *model.Cluster) error {
		s := incusos.From(c)

		n, ok := s.Nodes[node]
		if !ok || n.Unread != "" {
			return fmt.Errorf("%s's release wasn't read", node)
		}

		members, err := c.MemberNames()
		if err != nil {
			return err
		}

		var unread []error

		for _, name := range members {
			m := s.Nodes[name]

			switch {
			case m.Unread == "" && m.Release != n.Release:
				return fmt.Errorf("%s runs %s and member %s runs %s", node, n.Release, name, m.Release)
			case m.Unread != "" && c.Members[name].Status == Online:
				unread = append(unread, fmt.Errorf("%s is Online and its release wasn't read: %s", name, m.Unread))
			}
		}

		if len(unread) == 0 || slices.Contains(members, node) {
			return nil
		}

		return fmt.Errorf("%w. Run this again once every member that is Online answers on its IncusOS API. One that is down is passed over once Incus has it Offline", join(unread))
	}
}

// onlineMembers are the addresses of c's members that are Online, by name.
func onlineMembers(c *model.Cluster) []string {
	var addresses []string

	for _, name := range slices.Sorted(maps.Keys(c.Members)) {
		if c.Members[name].Status == Online {
			addresses = append(addresses, c.Nodes[name].Address)
		}
	}

	return addresses
}

// scope is what an operation takes from the cluster's topology: its nodes in order, its cluster section and the drives --wipe names, by node.
type scope struct {
	nodes    []string
	settings Settings
	wipe     map[string][]string
}

// afterRefusedResume ends the refusal of a resume's plan. The recorded model stays as it is, so only the flags of a resume can make another plan.
const afterRefusedResume = "The operation can't go on with this plan. If you gave this resume a wrong flag, correct it or leave it out. Otherwise abandon the operation and run it again"

// topologyGate adds the gate topology, and is what c's topology gives the operation, false when c's topology refuses it, and the gate then refuses the plan for good. only is the one node the operation changes, "" for all of them.
func topologyGate(p *plan.Plan, c *model.Cluster, operation string, named, wipe []string, only string) (scope, bool) {
	read := func(c *model.Cluster) (scope, error) {
		s, err := scopeOf(c.Topology, operation, named)
		if err != nil {
			return scope{}, err
		}

		for _, value := range wipe {
			err = s.addWipe(p, c, operation, value, only)
			if err != nil {
				return scope{}, err
			}
		}

		return s, nil
	}

	s, planned := read(c)
	if planned != nil && p.Resumed() {
		planned = fmt.Errorf("%w. %s", planned, afterRefusedResume)
	}

	p.Gate("topology", func(c *model.Cluster) error {
		if planned != nil {
			return planned // the plan has no step, whatever the topology gives on c
		}

		_, err := read(c)

		return err
	})

	return s, planned == nil
}

// scopeOf is what t gives an operation on the nodes named, before any --wipe. It refuses a missing topology and a node t lacks.
func scopeOf(t *topology.Topology, operation string, named []string) (scope, error) {
	if t == nil {
		return scope{}, fmt.Errorf("%s needs the cluster's topology, which a real cluster gets from an adapter whose nodes have addresses", operation)
	}

	settings, err := SettingsOf(t)
	if err != nil {
		return scope{}, err
	}

	s := scope{settings: settings, wipe: map[string][]string{}}
	for _, n := range t.Nodes {
		s.nodes = append(s.nodes, n.Name)
	}

	if len(s.nodes) == 0 {
		return scope{}, fmt.Errorf("topology %s has no nodes", t.Name)
	}

	for _, node := range named {
		if !slices.Contains(s.nodes, node) {
			return scope{}, fmt.Errorf("topology %s has no node %s", t.Name, node)
		}
	}

	return s, nil
}

// addWipe adds the drive that value of --wipe names, or refuses the value. only is the one node that the operation changes, "" for all of them.
func (s scope) addWipe(p *plan.Plan, c *model.Cluster, operation, value, only string) error {
	node, drive, ok := strings.Cut(value, ":")

	switch {
	case !ok:
		return fmt.Errorf("--wipe %s isn't <node>:<drive>", value)
	case !slices.Contains(s.nodes, node):
		return fmt.Errorf("--wipe %s names node %s, which topology %s lacks", value, node, c.Topology.Name)
	case only != "" && node != only:
		return fmt.Errorf("--wipe %s names node %s, and %s changes %s alone", value, node, operation, only)
	}

	for _, h := range plan.Hooks[WipeRefuser](p) {
		err := h.RefuseWipe(c, node, drive)
		if err != nil {
			return err
		}
	}

	drives, err := s.pooledDrives(p, c, node)
	if err != nil {
		return err
	}

	if !slices.Contains(drives, drive) {
		return fmt.Errorf("--wipe %s names drive %s, which no pool of topology %s has on %s", value, drive, c.Topology.Name, node)
	}

	s.wipe[node] = append(s.wipe[node], drive)

	return nil
}

// pooledDrives are node's drives that a pool is on, one of the scope's or of another module's of p.
func (s scope) pooledDrives(p *plan.Plan, c *model.Cluster, node string) ([]string, error) {
	var drives []string

	for _, pool := range s.settings.Pools {
		if !pool.inLocal(node) {
			drives = append(drives, pool.Drives...)
		}
	}

	for _, h := range plan.Hooks[DriveOwner](p) {
		own, err := h.OwnDrives(c, node)
		if err != nil {
			return nil, err
		}

		drives = append(drives, own...)
	}

	return drives, nil
}

// pools are what node needs from IncusOS for the scope's pools.
func (s scope) pools(c *model.Cluster, node string) []incusos.PoolSpec {
	return s.settings.PoolSpecs(c.Topology, incusos.From(c).Virtual, node)
}

// reach connects through t to the own Incus of the first of addresses that answers, and is its address.
func reach(ctx context.Context, t *module.Target, addresses []string) (incus.InstanceServer, string, error) {
	if len(addresses) == 0 {
		return nil, "", errors.New("no member is online")
	}

	var errs []error

	for _, address := range addresses {
		srv, err := t.Incus(ctx, "https://"+address)
		if err == nil {
			return srv, address, nil
		}

		errs = append(errs, fmt.Errorf("%s: %w", address, err))
	}

	return nil, "", answered(nil, errors.Join(errs...))
}

// wait waits for o to end within deadline, and is how it ended.
func wait(ctx context.Context, o incus.Operation, deadline time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()

	return answered(o, o.WaitContext(ctx))
}

// answered marks err final when Incus answered it, with an error status or as an operation o that ended in failure. Any other error got no answer.
func answered(o incus.Operation, err error) error {
	if err == nil {
		return nil
	}

	if api.StatusErrorCheck(err) || (o != nil && o.Get().StatusCode.IsFinal()) {
		return plan.Final(err)
	}

	return err
}
