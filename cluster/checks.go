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

// Healthy holds when the cluster is formed and its part was read, every member is Online and every pool is Created on every member.
var Healthy model.Check = func(c *model.Cluster) error {
	if c.Server == nil {
		return module.ErrNoCluster
	}

	s := From(c)

	var errs []error

	if s.Unread != "" {
		errs = append(errs, fmt.Errorf("the cluster's instances, pools and certificates weren't read: %s", s.Unread))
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
