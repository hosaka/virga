package cluster

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/model"
)

// Healthy is the check that the cluster is in service. It passes when the
// cluster is formed, every member has the status [Online], and every storage
// pool has the status Created on every member. Each storage pool that the
// topology lists must also have, on each member, the source that the topology
// gives it, as [PoolSources] says. Healthy is the check behind virga cluster
// healthy.
//
// It fails when the instances and certificates or the pools of the cluster
// couldn't be read, and when the cluster section of the topology isn't valid.
// Its error wraps [model.ErrNoCluster] when no cluster is formed, and
// [model.ErrMembersUnread] when the cluster didn't list its members. Any other
// error names each member and each pool that fails, on one line.
//
// Healthy doesn't judge whether an instance runs, and it doesn't look at what
// other modules own, such as replicated storage. The model must have the part
// of the cluster module, as for [From].
var Healthy model.Check = checkHealthy

func checkHealthy(c *model.Cluster) error {
	members, err := c.MemberNames()
	if err != nil {
		return err
	}

	s := From(c)

	var errs []error

	if s.Unread != "" {
		errs = append(errs, fmt.Errorf("the cluster's instances and certificates weren't read: %s", s.Unread))
	}

	errs = append(errs, poolsRead(s))

	for _, name := range members {
		errs = append(errs, online(name, c.Members[name]))
	}

	for _, pool := range slices.Sorted(maps.Keys(s.Pools)) {
		for _, member := range slices.Sorted(maps.Keys(s.Pools[pool])) {
			errs = append(errs, created(pool, member, s.Pools[pool][member]))
		}
	}

	errs = append(errs, PoolSources(c))

	return join(errs)
}

// PoolSources is the check that each storage pool is where the topology puts
// it. The source of a storage pool on a member says where Incus keeps the pool
// there, such as "local/data". PoolSources takes each pool that the cluster
// section of the topology lists, and compares its source on each member with
// the one that [Settings.Source] returns. It does so whatever status the member
// has.
//
// A source can differ when the code of a repository creates the pool. If the
// code names a dataset that doesn't exist, Incus usually creates the dataset,
// so nothing else fails.
//
// The check also fails when a pool was read and the model has no source for it.
// That is the case for a model that an earlier version of Virga recorded. If
// the section isn't valid, the check fails with the error of [SettingsOf].
//
// PoolSources passes over what Virga couldn't read, such as a pool on one
// member or all pools of the cluster. It also passes over a pool that is
// Pending in the PoolStatuses of the [State], because the cluster doesn't have
// that pool yet. [Healthy] fails in both cases.
//
// PoolSources also passes over a pool of the section that Incus doesn't list,
// such as a pool whose CreatedBy is [CreatedByCode] before the code of the
// repository defines it. It passes over a member that the topology lacks,
// because the topology gives the pool no source there. When the model has no
// topology, or the topology has no cluster section, there is nothing to compare
// and the check passes.
//
// The model must have the part of the cluster module, as for [From].
var PoolSources model.Check = func(c *model.Cluster) error {
	return compareSources(c, func(_ string, p Pool) bool { return p.Unread == "" })
}

// compareSources compares the source of each pool that the section lists and the cluster has with the topology's, in the entries of the topology's nodes that picked selects. A selected entry that wasn't read fails.
func compareSources(c *model.Cluster, picked func(member string, p Pool) bool) error {
	if c.Topology == nil {
		return nil
	}

	settings, err := SettingsOf(c.Topology)
	if err != nil {
		return err
	}

	pools := From(c).Pools

	var errs []error

	for _, pool := range slices.Sorted(maps.Keys(pools)) {
		if !clusterHas(c, pool) {
			continue
		}

		for _, member := range slices.Sorted(maps.Keys(pools[pool])) {
			want, listed := settings.Source(pool, member)
			if listed && hasNode(c.Topology, member) && picked(member, pools[pool][member]) {
				errs = append(errs, hasSource(pool, member, pools[pool][member], want))
			}
		}
	}

	return join(errs)
}

// MemberIs returns a check that passes when member is a member of the cluster
// and has status, such as [Online] or [Offline]. The check reads only the core
// of the model, so it also works on a model without the part of the cluster
// module.
func MemberIs(member string, status model.MemberStatus) model.Check {
	return func(c *model.Cluster) error {
		m, ok := c.Members[member]
		if !ok {
			return fmt.Errorf("%s isn't a member", member)
		}

		if m.Status != status {
			return fmt.Errorf("%s is %s, not %s", member, m.Status, status)
		}

		return nil
	}
}

// PoolsCreatedOn returns a check that passes when every storage pool of the
// cluster has the status Created on member. It passes when the cluster has no
// pool.
//
// The check fails when no cluster is formed, when the cluster didn't list its
// members, and when the pools couldn't be read, on the cluster or on member.
// The model must have the part of the cluster module, as for [From].
func PoolsCreatedOn(member string) model.Check {
	return createdOn(member, func(*model.Cluster, string) bool { return true })
}

// createdOn holds when each pool of the model that picked selects has the status Created on member.
func createdOn(member string, picked func(c *model.Cluster, pool string) bool) model.Check {
	return func(c *model.Cluster) error {
		err := formed(c)
		if err != nil {
			return err
		}

		s := From(c)

		err = poolsRead(s)
		if err != nil {
			return err
		}

		var errs []error

		for _, pool := range slices.Sorted(maps.Keys(s.Pools)) {
			if picked(c, pool) {
				errs = append(errs, PoolCreated(pool, member)(c))
			}
		}

		return join(errs)
	}
}

// poolsRead holds when the cluster's pools were read into s.
func poolsRead(s *State) error {
	if s.PoolsUnread != "" {
		return fmt.Errorf("the cluster's pools weren't read: %s", s.PoolsUnread)
	}

	return nil
}

// PoolCreated returns a check that passes when the storage pool named pool has
// the status Created on member. It fails when the pool wasn't read on member,
// which is also the case when the cluster has no such pool or no such member.
// The model must have the part of the cluster module, as for [From].
func PoolCreated(pool, member string) model.Check {
	return func(c *model.Cluster) error {
		p, ok := From(c).Pools[pool][member]
		if !ok {
			return fmt.Errorf("pool %s wasn't read on %s", pool, member)
		}

		return created(pool, member, p)
	}
}

// offIn is why node isn't off as c has it, nil when it is. asked says that this run sent it the request.
func offIn(c *model.Cluster, node string, asked bool) error {
	n, ok := From(c).Nodes[node]
	if !ok {
		return fmt.Errorf("%s isn't in the model", node)
	}

	return offNode(node, c.Nodes[node].Address, n, asked)
}

// offNode is why node isn't off as n reads it, nil when it is. asked says that this run sent it the request, and then a name that doesn't resolve counts as off, since the name server may have gone down with it.
func offNode(node, address string, n Node, asked bool) error {
	switch {
	case n.Answers:
		return fmt.Errorf("%s still answers at %s", node, address)
	case n.Unresolved != "" && !asked:
		return untold(node, n.Unresolved)
	}

	return nil
}

// untold is the error that name, of node's address, didn't resolve.
func untold(node, name string) error {
	return fmt.Errorf("the name %s doesn't resolve, so Virga can't tell whether %s is off", name, node)
}

// answersAtAddress holds when something answers at node's address.
func answersAtAddress(c *model.Cluster, node string) error {
	n, ok := From(c).Nodes[node]

	switch {
	case !ok:
		return fmt.Errorf("%s isn't in the model", node)
	case !n.Answers:
		return fmt.Errorf("nothing answers at %s's address %s: %s", node, c.Nodes[node].Address, n.Unread)
	}

	return nil
}

// isMember holds when node is a member, whatever its status.
func isMember(node string) model.Check {
	return func(c *model.Cluster) error {
		_, ok := c.Members[node]
		if !ok {
			return fmt.Errorf("%s isn't a member", node)
		}

		return nil
	}
}

// every holds when each of checks holds, and is their failures on one line.
func every(checks ...model.Check) model.Check {
	return func(c *model.Cluster) error {
		errs := make([]error, len(checks))
		for i, check := range checks {
			errs[i] = check(c)
		}

		return join(errs)
	}
}

func online(name string, m model.Member) error {
	if m.Status == Online {
		return nil
	}

	return fmt.Errorf("%s is %s: %s", name, m.Status, m.Message)
}

// hasSource holds when p, which member has of pool, was read with the source want.
func hasSource(pool, member string, p Pool, want string) error {
	switch {
	case p.Unread != "":
		return unreadOn(pool, member, p)
	case p.Source == "":
		return fmt.Errorf("pool %s on %s has no source in the model", pool, member)
	case p.Source != want:
		return fmt.Errorf("pool %s has the source %s on %s, and the topology gives it %s there", pool, p.Source, member, want)
	}

	return nil
}

// unreadOn is the error that p, which member has of pool, wasn't read.
func unreadOn(pool, member string, p Pool) error {
	return fmt.Errorf("pool %s on %s wasn't read: %s", pool, member, p.Unread)
}

func created(pool, member string, p Pool) error {
	if p.Unread != "" {
		return unreadOn(pool, member, p)
	}

	if p.Status != api.StoragePoolStatusCreated {
		return fmt.Errorf("pool %s is %s on %s", pool, p.Status, member)
	}

	return nil
}

// join is the errors that aren't nil on one line, nil when there are none.
func join(errs []error) error {
	var texts []string

	for _, err := range errs {
		if err != nil {
			texts = append(texts, err.Error())
		}
	}

	if len(texts) == 0 {
		return nil
	}

	return errors.New(strings.Join(texts, ", "))
}
