package cluster

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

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
	known, more := namedByModel(c, a.Node, own, byModule)

	// On a resume c is older than the failed join, which can have left pools that c lacks.
	if p.Resumed() {
		known, more = nil, true
	}

	_, member := c.Members[a.Node]
	if !member && !p.Finished(joinName(a.Node)) && (len(known) > 0 || more) {
		p.Caution(clearCaution(a.Node, known))
	}

	p.Step(clearStep(c, a.Node, clearSays(a.Node, known), members, own, byModule))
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

// clearStep deletes what an earlier join left of node, unless node is a member: the server certificates named node in the trust store, then the pools in node's own Incus that are in the join's way. say is what the step says of itself. own are the pools that the cluster module itself answers the join for, and byModule names the module that answers for a pool.
func clearStep(c *model.Cluster, node, say string, members, own []string, byModule map[string]string) plan.Step {
	address := c.Nodes[node].Address

	return plan.Step{
		Name: "clear what an earlier join left of " + node,
		Say:  say,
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

// onlyDatasets ends what Virga says of the pools that a clear step deletes when it can't name them.
const onlyDatasets = ". Only a pool that has the driver zfs and a dataset as its source is deleted"

// clearSays is what the clear step of node says, with pools, the names of those that it deletes as far as the model has them.
func clearSays(node string, pools []string) string {
	under := "the pool"
	if len(pools) > 1 {
		under = "the pools"
	}

	if len(pools) == 0 {
		under += onlyDatasets
	}

	return fmt.Sprintf("delete the server certificates named %s that an earlier join left in the cluster's trust store, with DELETE /1.0/certificates/<fingerprint>, and %s, with DELETE /1.0/storage-pools/<pool>. That destroys what is under %s", node, poolsToClear(node, pools), under)
}

// clearCaution is the caution of a plan whose clear step deletes pools in node's own Incus, named as far as the model has them.
func clearCaution(node string, pools []string) string {
	caution := fmt.Sprintf("deletes %s, which destroys the data there", poolsToClear(node, pools))
	if len(pools) == 0 {
		caution += onlyDatasets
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

// inTheWay are the names of the pools to delete among pools, which are in node's own Incus: each that own has, byModule lacks, is on no shared storage by what driver tells, is on a dataset, and nothing uses. It fails, without a name, with each pool that byModule has and each other one of own that must stay.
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

		shared, noDataset := notShared(node, pool, driver(pool.Driver)), onDataset(node, pool)

		switch {
		case ofModule:
			errs = append(errs, fmt.Errorf("%s's own Incus has the pool %s, which the %s module answers the join for. Virga doesn't delete it, since that can delete what the cluster has outside %s. Install %s again", node, pool.Name, answering, node, node))
		case shared != nil:
			errs = append(errs, shared)
		case noDataset != nil:
			errs = append(errs, noDataset)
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

// onDataset holds when pool is a zfs pool whose source is a dataset, the one kind whose deletion Virga knows to take nothing else with it.
func onDataset(node string, pool OwnPool) error {
	// A source with a slash at its start is the path of a file or a disk, which has a whole pool.
	dataset := strings.Contains(pool.Source, "/") && !strings.HasPrefix(pool.Source, "/")

	switch {
	case pool.Source == "":
		return fmt.Errorf("%s's own Incus has the pool %s, and Virga can't tell what its source is. Install %s again", node, pool.Name, node)
	case pool.Driver != "zfs":
		return fmt.Errorf("%s's own Incus has the pool %s, which has the driver %s, and Virga can't tell what its deletion takes with it. Install %s again", node, pool.Name, pool.Driver, node)
	case !dataset:
		return fmt.Errorf("%s's own Incus has the pool %s, whose source is the whole pool %s. Virga doesn't delete it, since nothing makes that pool again. Install %s again", node, pool.Name, pool.Source, node)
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
