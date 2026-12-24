package cluster

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// Healthy holds when the cluster is formed, its lists and pools were read, every member is Online and every pool is Created on every member.
var Healthy model.Check = func(c *model.Cluster) error {
	if c.Server == nil {
		return module.ErrNoCluster
	}

	s := From(c)

	var errs []error

	if s.Unread != "" {
		errs = append(errs, fmt.Errorf("the cluster's instances and certificates weren't read: %s", s.Unread))
	}

	if s.PoolsUnread != "" {
		errs = append(errs, fmt.Errorf("the cluster's pools weren't read: %s", s.PoolsUnread))
	}

	for _, name := range slices.Sorted(maps.Keys(c.Members)) {
		errs = append(errs, online(name, c.Members[name]))
	}

	for _, pool := range slices.Sorted(maps.Keys(s.Pools)) {
		for _, member := range slices.Sorted(maps.Keys(s.Pools[pool])) {
			errs = append(errs, created(pool, member, s.Pools[pool][member]))
		}
	}

	return join(errs)
}

// MemberIs holds when member is a member with status.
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

// PoolsCreatedOn holds when every pool of the cluster's part is Created on member.
func PoolsCreatedOn(member string) model.Check {
	return func(c *model.Cluster) error {
		if c.Server == nil {
			return module.ErrNoCluster
		}

		s := From(c)
		if s.PoolsUnread != "" {
			return fmt.Errorf("the cluster's pools weren't read: %s", s.PoolsUnread)
		}

		var errs []error
		for _, pool := range slices.Sorted(maps.Keys(s.Pools)) {
			errs = append(errs, PoolCreated(pool, member)(c))
		}

		return join(errs)
	}
}

// PoolCreated holds when pool is Created on member.
func PoolCreated(pool, member string) model.Check {
	return func(c *model.Cluster) error {
		p, ok := From(c).Pools[pool][member]
		if !ok {
			return fmt.Errorf("pool %s wasn't read on %s", pool, member)
		}

		return created(pool, member, p)
	}
}

// Off holds when nothing answers at node's address. It fails when the address's name didn't resolve, since nothing was asked there.
func Off(node string) model.Check {
	return func(c *model.Cluster) error {
		return offIn(c, node, false)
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
	return fmt.Errorf("the name %s doesn't resolve, so whether %s is off can't be told", name, node)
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

func created(pool, member string, p Pool) error {
	if p.Unread != "" {
		return fmt.Errorf("pool %s on %s wasn't read: %s", pool, member, p.Unread)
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
