package cluster

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/lxc/incus/v7/shared/api"
	"github.com/lxc/incus/v7/shared/cliconfig"
	incustls "github.com/lxc/incus/v7/shared/tls"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
)

// formDeadline is how long the founder's operation may take to form the cluster, and the form step's Done after it.
const formDeadline = time.Minute

// BootstrapArgs are the arguments of [Bootstrap], which is the command virga
// cluster bootstrap.
type BootstrapArgs struct {
	// Founder is the name of the node that forms the cluster, from
	// --founder. If it is "", the founder is the first node of the
	// topology. A hook of Bootstrapper gets the name of the founder here in
	// both cases.
	Founder string `flag:"founder" help:"The node that forms the cluster (default the first in the topology)"`

	// Wipe names the drives that the bootstrap erases before it creates
	// their pool, from --wipe. Each value is <node>:<drive>, with the names
	// of the topology.
	Wipe []string `flag:"wipe" help:"Erase this drive before its pool is created, given as <node>:<drive>. Can be given more than once"`
}

// Bootstrapper is a module that takes part in a bootstrap, which is the
// operation [Bootstrap].
type Bootstrapper interface {
	// ClusterFormed adds to the plan p what the module does when the
	// founder is a cluster of one member, before any other node joins. The
	// steps before it give the founder its storage, form the cluster on it
	// and create the storage pools of the topology there. A pool whose
	// CreatedBy is [CreatedByCode] has its storage then, but Incus doesn't
	// have the pool yet.
	//
	// Virga calls ClusterFormed while it makes the plan, and c is the model
	// that the plan is made from. That model is from before the first step
	// ran, also when the operation is resumed, so the cluster is usually
	// not formed in c. Read what only a formed cluster has in a step or in
	// the check of a wait, and not from c.
	//
	// a has the arguments of the bootstrap. Its Founder names the founder,
	// also when --founder didn't.
	ClusterFormed(p *plan.Plan, c *model.Cluster, a BootstrapArgs)
}

// Bootstrap is the operation behind virga cluster bootstrap. It forms a cluster
// from the installed nodes of the topology and creates the storage pools of the
// topology on it. For a pool whose CreatedBy is [CreatedByCode], it prepares
// the storage on each node, and the code of the repository creates the pool
// later.
//
// Its plan has these parts, in this order:
//
//   - The founder gets its storage and forms the cluster, and Virga creates the
//     storage pools on it.
//   - Virga calls [Bootstrapper.ClusterFormed] of each module.
//   - Each other node joins, in the order of the topology. A join has the same
//     entries as [Join] and calls the same hooks.
//   - Virga waits until every member reaches every other member. For a real
//     cluster, the last step adds the remote of the cluster to the
//     configuration of the Incus client.
//
// Bootstrap.With(BootstrapArgs{}) returns the intent to run the operation, for
// a layer or a test. [Clustered] is the layer that it builds.
var Bootstrap = op.New(bootstrapSpec)

// bootstrapSpec is what declares Bootstrap: its help and its plan.
var bootstrapSpec = op.Spec[BootstrapArgs]{
	Name:    "bootstrap",
	Summary: "Form a cluster from the installed nodes of the topology",
	Description: `Form a cluster from the installed nodes of the topology, and create its storage pools.
No drive is erased unless you name it with --wipe.

One node, the founder, comes first. It gets its storage and forms the cluster, and Virga
creates the storage pools on it. Then the other nodes join in the order of the topology,
as with virga cluster join. Each member has its name in the topology. The bootstrap ends
when every member can reach every other member.

A join that failed can leave storage pools in the node's own Incus, and they block the
next join. Before a node joins, Virga deletes each pool there that has the name of a pool
that the join creates, with everything under it.

Virga deletes only a pool that has the driver zfs and a dataset as its source, such as
data/incus. It stops and deletes none of them if one has another driver, takes up a whole
zfs pool or has a source that Virga can't read. It also stops if something uses one, if
one belongs to another module, such as linstor, or if its storage can be shared.

Virga doesn't create a storage pool that has created_by: code in the topology. It prepares
the storage of the pool on each node, and the code of your repository creates the Incus
pool later.

For a real cluster, give the name of the new cluster with --cluster. Other commands need
an Incus remote of that name. Here your Incus client must not have one yet, because the
last step adds it.`,
	Examples: []string{
		"virga cluster bootstrap",
		"virga cluster bootstrap --founder node-2 --dry-run",
		"virga cluster bootstrap --wipe node-2:data",
		"virga cluster bootstrap --cluster home --dry-run",
	},
	Plan:  planBootstrap,
	Forms: true,
	TakesPart: func(m module.Module) bool {
		_, bootstraps := m.(Bootstrapper)

		return bootstraps || takesPartInJoin(m)
	},
}

// planBootstrap forms the cluster on the founder with its pools, joins every other node to it, waits until they all reach each other, then adds a real cluster's remote.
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

	if len(s.nodes) > 1 {
		p.Summary(fmt.Sprintf("forms a cluster of %s, founded by %s", strings.Join(s.nodes, ", "), founder))
	} else {
		p.Summary("forms a cluster of " + founder + " alone")
	}

	p.Section(founder)
	incusos.StorageSteps(p, c, founder, s.pools(c, founder), s.wipe[founder])
	p.Step(formStep(c, founder))

	toCreate := slices.DeleteFunc(slices.Clone(s.settings.Pools), func(pool PoolSettings) bool { return pool.CreatedBy == CreatedByCode })
	for _, pool := range toCreate {
		source, _ := s.settings.Source(pool.Name, founder)
		p.Step(poolStep(c, founder, pool, source))
	}

	a.Founder = founder

	p.Section("on the formed cluster")

	for _, h := range plan.Hooks[Bootstrapper](p) {
		h.ClusterFormed(p, c, a)
	}

	var members []model.Check

	for _, node := range s.nodes {
		members = append(members, MemberIs(node, Online))

		if node != founder {
			p.Section(node)
			joinEntries(p, c, s, JoinArgs{Node: node, Wipe: a.Wipe}, []string{c.Nodes[founder].Address}, toCreate, nil, nil)
		}
	}

	p.Section("after the last join")

	if len(s.nodes) > 1 {
		p.Wait(plan.PeersWait())
	}

	if !incusos.From(c).Virtual {
		p.Step(remoteStep(c, founder, s.nodes))
	}

	p.Post("every node is an online member", every(members...))
	p.Post("every pool is created on every member", poolsCreated)
}

// formsCluster begins the name of the step that forms the cluster, which a bootstrap has before its joins.
const formsCluster = "form the cluster on "

// Bootstraps reports whether p is the plan of a bootstrap. Virga calls the
// hooks of [Joiner] for virga cluster join and for each join of a bootstrap,
// and a hook calls Bootstraps to tell the two apart.
//
// Bootstraps looks for the step that forms the cluster among the entries of p,
// so it reports true only when p has that step. The plan of a bootstrap has the
// step when Virga calls a hook of [Bootstrapper], [Joiner] or
// [MemberConfigurer]. It doesn't have the step yet when Virga calls
// [DriveOwner.OwnDrives] or [WipeRefuser.RefuseWipe].
func Bootstraps(p *plan.Plan) bool {
	return slices.ContainsFunc(p.Entries(), func(e plan.Entry) bool { return strings.HasPrefix(e.Name(), formsCluster) })
}

// formStep sets founder's cluster address and enables clustering on it under its name.
func formStep(c *model.Cluster, founder string) plan.Step {
	address := c.Nodes[founder].Address

	return plan.Step{
		Name: formsCluster + founder,
		Say:  fmt.Sprintf("set %s's cluster.https_address to %s with PUT /1.0, and enable clustering on it as member %s with PUT /1.0/cluster", founder, address, founder),
		Do: func(ctx context.Context, a *plan.Action) error {
			srv, _, err := reach(ctx, a.Target, []string{address})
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

// poolStep creates the Incus pool on founder with source, its source there.
func poolStep(c *model.Cluster, founder string, pool PoolSettings, source string) plan.Step {
	return plan.Step{
		Name: "create pool " + pool.Name,
		Say:  fmt.Sprintf("create the Incus pool %s, %s on %s's %s, with POST /1.0/storage-pools", pool.Name, pool.Driver, founder, source),
		Do: func(ctx context.Context, a *plan.Action) error {
			post := api.StoragePoolsPost{Name: pool.Name, Driver: pool.Driver}

			return CreatePool(ctx, a.Target, c, founder, post, api.ConfigMap{"source": source})
		},
		Done: PoolCreated(pool.Name, founder),
	}
}

// CreatePool creates a storage pool of Incus through the Incus of founder. It
// defines the pool on founder and on no other member. If the cluster has other
// members, define the pool on every member with [DefinePool] first. CreatePool
// is made for the Do of a step, such as one that [Bootstrapper.ClusterFormed]
// adds.
//
// post has the name and the driver of the pool, and the configuration that is
// the same on every member. own is the configuration that founder has for
// itself, such as source, and it can be nil. t is the target to reach the
// cluster through, and c is a model that has the address of founder.
//
// What CreatePool does depends on what the cluster has of the pool:
//
//   - If the cluster doesn't have the pool, CreatePool defines it on founder
//     with own, and then creates it with post.
//   - If the pool has the status Created, CreatePool does nothing.
//   - If the pool has the status Errored, an earlier create failed. Incus kept
//     the configuration from it and refuses a request that brings one, so
//     CreatePool creates the pool with post without its configuration.
//   - If the pool has any other status, CreatePool creates it with post.
//
// If Incus answers a request with an error, CreatePool marks the error with
// [plan.Final], so that the step fails at once.
func CreatePool(ctx context.Context, t *module.Target, c *model.Cluster, founder string, post api.StoragePoolsPost, own api.ConfigMap) error {
	srv, _, err := reach(ctx, t, []string{c.Nodes[founder].Address})
	if err != nil {
		return err
	}

	existing, _, err := srv.GetStoragePool(post.Name)

	switch {
	case api.StatusErrorCheck(err, http.StatusNotFound):
		err = srv.UseTarget(founder).CreateStoragePool(api.StoragePoolsPost{Name: post.Name, Driver: post.Driver, StoragePoolPut: api.StoragePoolPut{Config: own}})
	case err == nil && existing.Status == api.StoragePoolStatusCreated:
		return nil
	case err == nil && existing.Status == api.StoragePoolStatusErrored:
		// Incus has the config from the create that failed, and refuses one that brings any.
		post.Config = nil
	}

	if err != nil {
		return answered(nil, err)
	}

	return answered(nil, srv.CreateStoragePool(post))
}

// DefinePool defines a storage pool of Incus on member, through the Incus of
// member. The pool then has the status Pending there. When each member has the
// pool defined, [CreatePool] creates it for the cluster. DefinePool is made for
// the Do of a step.
//
// DefinePool reads the pool first. If the pool is defined on member already,
// DefinePool changes nothing and returns nil. It does not compare the
// configuration there with post.
//
// post has the name and the driver of the pool. Its configuration has only keys
// that each member sets for itself, such as source, because Incus refuses every
// other key and a description here. t is the target to reach the cluster
// through, and c is a model that has the address of member.
//
// If Incus answers a request with an error, DefinePool marks the error with
// [plan.Final], so that the step fails at once.
func DefinePool(ctx context.Context, t *module.Target, c *model.Cluster, member string, post api.StoragePoolsPost) error {
	srv, _, err := reach(ctx, t, []string{c.Nodes[member].Address})
	if err != nil {
		return err
	}

	existing, _, err := srv.GetStoragePool(post.Name)
	if err != nil && !api.StatusErrorCheck(err, http.StatusNotFound) {
		return answered(nil, err)
	}

	if err == nil && slices.Contains(existing.Locations, member) {
		return nil
	}

	return answered(nil, srv.UseTarget(member).CreateStoragePool(post))
}

// remoteStep adds the Incus client's remote of the cluster at the addresses of nodes, pinning the certificate founder presents.
func remoteStep(c *model.Cluster, founder string, nodes []string) plan.Step {
	return plan.Step{
		Name: "add the client's remote",
		Say:  fmt.Sprintf("add the cluster's remote to the Incus client's configuration, at %s with its certificate pinned, unless the client has it", strings.Join(remoteAddresses(c, nodes), ", ")),
		Do: func(ctx context.Context, a *plan.Action) error {
			return addRemote(ctx, a, c, founder, nodes)
		},
	}
}

// addRemote gives a target without a remote one with the cluster's certificate pinned, then moves what the modules kept to the certificate's fingerprint.
func addRemote(ctx context.Context, a *plan.Action, c *model.Cluster, founder string, nodes []string) error {
	name, path := a.Target.Name, a.Target.Config
	if a.Target.ID != module.RemoteID(name) {
		a.Say(fmt.Sprintf("the cluster is reached through remote %s, so the client has it already", name))

		return nil
	}

	if path == "" {
		return fmt.Errorf("target %s names no Incus client configuration to add its remote to", name)
	}

	certificate, err := clusterCertificate(ctx, a, c.Nodes[founder].Address)
	if err != nil {
		return err
	}

	conf, err := cliconfig.LoadConfig(path)
	if err != nil {
		return fmt.Errorf("the Incus client's configuration %s: %w", path, err)
	}

	addresses := remoteAddresses(c, nodes)

	old, ok := conf.Remotes[name]
	if ok && !slices.Equal(old.Addrs, addresses) {
		return plan.Final(fmt.Errorf("the Incus client's configuration %s has a remote %s at %s, not at %s. Remove it with incus remote remove %s", path, name, strings.Join(old.Addrs, ", "), strings.Join(addresses, ", "), name))
	}

	if ok {
		err = sameCertificate(conf.ServerCertPath(name), name, certificate, c.Nodes[founder].Address)
		if err != nil {
			return plan.Final(err)
		}
	}

	// A remote already there keeps what the user set on it, such as the project incus project switch stores.
	if !ok {
		conf.Remotes[name] = cliconfig.Remote{Addrs: addresses, Protocol: "incus", AuthType: api.AuthenticationMethodTLS}
	}

	err = saveServerCertificate(conf.ServerCertPath(name), certificate)
	if err != nil {
		return fmt.Errorf("saving the certificate of remote %s: %w", name, err)
	}

	err = saveConfig(conf, path)
	if err != nil {
		return fmt.Errorf("saving the Incus client's configuration %s: %w", path, err)
	}

	a.Say(fmt.Sprintf("remote %s is at %s", name, strings.Join(addresses, ", ")))

	return a.Target.Rehome(ctx, certificate)
}

// sameCertificate holds when the certificate stored at path for remote is the one read at address, or none is stored.
func sameCertificate(path, remote, read, address string) error {
	stored, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("the stored certificate of remote %s: %w", remote, err)
	}

	pinned, err := incustls.CertFingerprintStr(string(stored))
	if err != nil {
		return fmt.Errorf("the stored certificate of remote %s, %s: %w", remote, path, err)
	}

	presented, err := incustls.CertFingerprintStr(read)
	if err != nil {
		return fmt.Errorf("the certificate read at %s: %w", address, err)
	}

	if pinned == presented {
		return nil
	}

	return fmt.Errorf("the Incus client has the certificate %s stored for the remote %s, and the one read at %s is %s, over a connection that isn't verified. The stored one is left as it is. If it is of a cluster that is gone, remove the remote with incus remote remove %s and go on. If it isn't, something else answers at that address", pinned, remote, address, presented, remote)
}

// clusterCertificate is the PEM certificate of the cluster the node at address is a member of.
func clusterCertificate(ctx context.Context, a *plan.Action, address string) (string, error) {
	srv, _, err := reach(ctx, a.Target, []string{address})
	if err != nil {
		return "", err
	}

	server, _, err := srv.GetServer()
	if err != nil {
		return "", answered(nil, err)
	}

	if server.Environment.Certificate == "" {
		return "", fmt.Errorf("%s gives no certificate", address)
	}

	return server.Environment.Certificate, nil
}

// saveServerCertificate writes the certificate at path, in a directory only this user can read when it's new.
func saveServerCertificate(path, certificate string) error {
	err := os.MkdirAll(filepath.Dir(path), 0o700)
	if err != nil {
		return err
	}

	return replaceFile(path, func(temp string) error {
		return os.WriteFile(temp, []byte(certificate), 0o600)
	})
}

// remoteAddresses are the URLs of nodes.
func remoteAddresses(c *model.Cluster, nodes []string) []string {
	var urls []string
	for _, node := range nodes {
		urls = append(urls, "https://"+c.Nodes[node].Address)
	}

	return urls
}

// founds holds when no cluster is formed yet or founder is a member of it, so the form step can't form a second one.
func founds(founder string) model.Check {
	return func(c *model.Cluster) error {
		members, err := c.MemberNames()

		switch {
		case errors.Is(err, model.ErrNoCluster), slices.Contains(members, founder):
			return nil
		case err != nil:
			return err
		}

		return fmt.Errorf("a cluster of %s is formed already and %s isn't a member, so %s would form a second one. Name one of its members with --founder", strings.Join(members, ", "), founder, founder)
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
	members, err := c.MemberNames()
	if err != nil {
		return err
	}

	var errs []error
	for _, member := range members {
		errs = append(errs, PoolsCreatedOn(member)(c))
	}

	return join(errs)
}
