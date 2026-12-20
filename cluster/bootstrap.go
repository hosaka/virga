package cluster

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
)

// formDeadline is how long the founder's operation may take to form the cluster, and the form step's Done after it.
const formDeadline = time.Minute

// BootstrapArgs are the arguments of virga cluster bootstrap.
type BootstrapArgs struct {
	Founder string   `flag:"founder" help:"The node that forms the cluster, the topology's first when not given"`
	Wipe    []string `flag:"wipe" help:"A drive to wipe before its pool is created, as <node>:<drive>. Never implied"`
}

// Bootstrapper is a module that takes part in bootstrap.
type Bootstrapper interface {
	// ClusterFormed adds what the module does once the founder is a cluster, before any join.
	ClusterFormed(p *plan.Plan, c *model.Cluster, a BootstrapArgs)
}

// Bootstrap forms the cluster the topology describes from its installed nodes.
var Bootstrap = op.New(op.Spec[BootstrapArgs]{
	Name:    "bootstrap",
	Summary: "Form the cluster the topology describes from its installed nodes",
	Description: `Form the cluster the topology describes from its installed nodes. The founder gets its
storage and forms the cluster under its name in the topology, and the cluster's pools are
created on it. Then every other node joins in topology order, each with its storage, as
virga cluster join joins it. A drive is wiped only when --wipe names it.`,
	Examples: []string{
		"virga cluster bootstrap",
		"virga cluster bootstrap --founder node-2 --dry-run",
		"virga cluster bootstrap --wipe node-2:data",
	},
	Plan: planBootstrap,
	TakesPart: func(m module.Module) bool {
		_, bootstraps := m.(Bootstrapper)
		_, joins := m.(Joiner)

		return bootstraps || joins
	},
})

// planBootstrap forms the cluster on the founder with its pools, then joins every other node to it.
func planBootstrap(p *plan.Plan, c *model.Cluster, a BootstrapArgs) {
	var named []string
	if a.Founder != "" {
		named = []string{a.Founder}
	}

	s, ok := topologyGate(p, c, "bootstrap", named, a.Wipe, "")
	if !ok {
		return
	}

	founder := cmp.Or(a.Founder, s.nodes[0])
	p.Gate(founder+" founds the cluster", founds(founder))

	for _, node := range s.nodes {
		p.Gate(fmt.Sprintf("node %s can cluster", node), joinable(node))
	}

	p.Gate("one release", oneRelease(s.nodes))

	for _, node := range s.nodes {
		incusos.StorageGates(p, c, node, s.pools(c, node))
	}

	incusos.StorageSteps(p, c, founder, s.pools(c, founder), s.wipe[founder])
	p.Step(formStep(c, founder))

	for _, pool := range s.settings.Pools {
		p.Step(poolStep(c, founder, pool))
	}

	for _, h := range plan.Hooks[Bootstrapper](p) {
		h.ClusterFormed(p, c, a)
	}

	var members []model.Check

	for _, node := range s.nodes {
		members = append(members, MemberIs(node, Online))

		if node != founder {
			joinEntries(p, c, s, JoinArgs{Node: node, Wipe: a.Wipe}, []string{c.Nodes[founder].Address})
		}
	}

	p.Post("every node is an online member", every(members...))
	p.Post("every pool is created on every member", poolsCreated)
}

// formStep sets founder's cluster address and enables clustering on it under its name.
func formStep(c *model.Cluster, founder string) plan.Step {
	address := c.Nodes[founder].Address

	return plan.Step{
		Name: "form the cluster on " + founder,
		Say:  fmt.Sprintf("set %s's cluster.https_address to %s with PUT /1.0, and enable clustering on it as member %s with PUT /1.0/cluster", founder, address, founder),
		Do: func(ctx context.Context, a *plan.Action) error {
			srv, _, err := reach(ctx, a, []string{address})
			if err != nil {
				return err
			}

			server, etag, err := srv.GetServer()
			if err != nil {
				return answered(nil, err)
			}

			put := server.Writable()
			if put.Config == nil {
				put.Config = api.ConfigMap{}
			}

			put.Config["cluster.https_address"] = address

			err = srv.UpdateServer(put, etag)
			if err != nil {
				return answered(nil, err)
			}

			o, err := srv.UpdateCluster(api.ClusterPut{Cluster: api.Cluster{ServerName: founder, Enabled: true}}, "")
			if err != nil {
				return answered(o, err)
			}

			return wait(ctx, o, formDeadline)
		},
		Done:     isMember(founder),
		Deadline: formDeadline,
	}
}

// poolStep creates the Incus pool on founder, first defining it there with its source unless the cluster has it.
func poolStep(c *model.Cluster, founder string, pool PoolSettings) plan.Step {
	address := c.Nodes[founder].Address

	return plan.Step{
		Name: "create pool " + pool.Name,
		Say:  fmt.Sprintf("create the Incus pool %s, %s on %s's %s, with POST /1.0/storage-pools", pool.Name, pool.Driver, founder, source(pool.Name)),
		Do: func(ctx context.Context, a *plan.Action) error {
			srv, _, err := reach(ctx, a, []string{address})
			if err != nil {
				return err
			}

			existing, _, err := srv.GetStoragePool(pool.Name)

			switch {
			case api.StatusErrorCheck(err, http.StatusNotFound):
				err = srv.UseTarget(founder).CreateStoragePool(api.StoragePoolsPost{Name: pool.Name, Driver: pool.Driver, StoragePoolPut: api.StoragePoolPut{Config: api.ConfigMap{"source": source(pool.Name)}}})
			case err == nil && existing.Status == api.StoragePoolStatusCreated:
				return nil
			}

			if err != nil {
				return answered(nil, err)
			}

			return answered(nil, srv.CreateStoragePool(api.StoragePoolsPost{Name: pool.Name, Driver: pool.Driver}))
		},
		Done: poolCreated(pool.Name, founder),
	}
}

// founds holds when no cluster is formed yet or founder is a member of it, so the form step can't form a second one.
func founds(founder string) model.Check {
	return func(c *model.Cluster) error {
		_, member := c.Members[founder]
		if c.Server == nil || member {
			return nil
		}

		members := strings.Join(slices.Sorted(maps.Keys(c.Members)), ", ")

		return fmt.Errorf("a cluster of %s is formed already and %s isn't a member, so %s would form a second one. Name one of its members with --founder", members, founder, founder)
	}
}

// oneRelease holds when every one of nodes whose IncusOS was read runs the same release.
func oneRelease(nodes []string) model.Check {
	return func(c *model.Cluster) error {
		s := incusos.From(c)
		first := ""

		for _, name := range nodes {
			n, ok := s.Nodes[name]

			switch {
			case !ok || n.Unread != "":
				continue
			case first == "":
				first = name
			case n.Release != s.Nodes[first].Release:
				return fmt.Errorf("%s runs %s and %s runs %s", first, s.Nodes[first].Release, name, n.Release)
			}
		}

		return nil
	}
}

// poolsCreated holds when every pool is Created on every member.
func poolsCreated(c *model.Cluster) error {
	if c.Server == nil {
		return module.ErrNoCluster
	}

	var errs []error
	for _, member := range slices.Sorted(maps.Keys(c.Members)) {
		errs = append(errs, PoolsCreatedOn(member)(c))
	}

	return join(errs)
}
