package cluster_test

import (
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
)

func TestClearCertificate(t *testing.T) {
	leftover := []cluster.Certificate{{Name: "node-3", Type: "server", Fingerprint: "f3"}}
	done := stepOf(t, joinPlan(formed(nodes(3), "node-1", "node-2"), cluster.JoinArgs{Node: "node-3"}), clearsNode3).Done

	err := done(formed(nodes(3), "node-1", "node-2"))
	if err != nil {
		t.Fatalf("Done with no certificate named node-3: %v", err)
	}

	joined := formed(nodes(3), "node-1", "node-2", "node-3")
	cluster.From(joined).Certificates = leftover

	err = done(joined)
	if err != nil {
		t.Fatalf("Done with node-3 a member: %v", err)
	}

	left := formed(nodes(3), "node-1", "node-2")
	cluster.From(left).Certificates = leftover
	requireFails(t, done(left), "node-3", "f3")

	node := fake.NewNode(t)
	node.Handle("/1.0", server("node-1", true))
	node.Handle("/1.0/certificates", []api.Certificate{
		certificate("node-1", api.CertificateTypeServer, "f1", node),
		certificate("node-3", api.CertificateTypeServer, "f3", node),
		certificate("node-3", api.CertificateTypeClient, "c3", node),
	})
	listPools(node)

	joining := fake.NewNode(t)
	joining.Handle("/1.0", server("node-3", false))
	listPools(joining)

	for _, fingerprint := range []string{"f1", "f3", "c3"} {
		node.HandleFunc("/1.0/certificates/"+fingerprint, func(*http.Request) (int, any) { return http.StatusOK, nil })
	}

	for _, members := range [][]string{{"node-1"}, {"node-1", "node-3"}} {
		var listed []api.ClusterMember
		for _, name := range members {
			listed = append(listed, member(name, node, "Online", "Fully operational"))
		}

		node.Handle("/1.0/cluster/members", listed)

		before := len(node.Requests())
		c := at(at(formed(nodes(3), "node-1"), "node-1", node), "node-3", joining)
		a, got := action(envTarget(t, []*fake.Node{node, joining}))

		err := stepOf(t, joinPlan(c, cluster.JoinArgs{Node: "node-3"}), clearsNode3).Do(t.Context(), a)
		if err != nil {
			t.Fatalf("Do with the members %v: %v", members, err)
		}

		var deletes []string

		for _, r := range node.Requests()[before:] {
			if strings.HasPrefix(r, "DELETE ") {
				deletes = append(deletes, r)
			}
		}

		if len(members) == 1 {
			requireNames(t, "DELETE requests", deletes, []string{"DELETE /1.0/certificates/f3"})

			if len(got.said) != 1 || !strings.Contains(got.said[0], "f3") || !strings.Contains(got.said[0], "node-3") {
				t.Fatalf("Do said %q, want one line naming f3 and node-3", got.said)
			}

			continue
		}

		if len(deletes) != 0 || len(got.said) != 0 {
			t.Fatalf("with node-3 a member Do sent %v and said %q, want nothing", deletes, got.said)
		}
	}
}

// clearsNode3 is the name of the clear step of node-3's join.
const clearsNode3 = "clear what an earlier join left of node-3"

// zfs is the driver of a pool on a cluster whose Incus lists zfs as not remote.
var zfs = cluster.Driver{Name: "zfs", Listed: true}

// twoPools is a cluster of node-1 that node-3 is to join. It has the pool data of the section and the pool local outside it, and bulk of the section is Pending.
func twoPools(t *testing.T) *model.Cluster {
	t.Helper()

	c := formed(nodes(3), "node-1")
	c.Topology.Modules["cluster"] = withSection(t, `pools:
  - {name: data, driver: zfs, drives: [data]}
  - {name: bulk, driver: zfs, in_local: [node-1, node-2, node-3]}`).Modules["cluster"]

	s := cluster.From(c)
	givePool(s, "data", api.StoragePoolStatusCreated, s.Pools["data"])
	givePool(s, "local", api.StoragePoolStatusCreated, map[string]cluster.Pool{"node-1": createdFrom("local/incus")})
	s.Drivers = map[string]cluster.Driver{"data": zfs, "local": zfs, "bulk": zfs}
	givePool(s, "bulk", api.StoragePoolStatusPending, map[string]cluster.Pool{"node-1": {Status: api.StoragePoolStatusPending}})

	return c
}

// cleared is what a clear step did: the requests node-3 saw, the deletes among them, what the step said, and its error.
type cleared struct {
	asked, deleted, said []string
	err                  error
}

// listing is a member's answer on GET /1.0, with drivers as what it supports.
func listing(drivers ...api.ServerStorageDriverInfo) api.Server {
	s := server("node-1", true)
	s.Environment.StorageSupportedDrivers = drivers

	return s
}

// zfsPool is the zfs pool named name in a node's own Incus, on a dataset, with what uses it.
func zfsPool(name string, usedBy ...string) api.StoragePool {
	return ownPool(name, "zfs", name+"/incus", usedBy...)
}

// ownPool is a pool in a node's own Incus with source as its source there, and with what uses it.
func ownPool(name, driver, source string, usedBy ...string) api.StoragePool {
	return api.StoragePool{Name: name, Driver: driver, UsedBy: usedBy, StoragePoolPut: api.StoragePoolPut{Config: map[string]string{"source": source}}}
}

// inCluster is a member's answer on the cluster's pools, with each of names there as status.
func inCluster(status string, names ...string) []api.StoragePool {
	var pools []api.StoragePool
	for _, name := range names {
		pools = append(pools, api.StoragePool{Name: name, Status: status})
	}

	return pools
}

// runClear runs the clear step of node-3 in the plan planOf builds from c. The fake of node-1 lists members, the drivers zfs and ceph, and five pools that are Created, after change. node-3's own Incus answers as s and has pools.
func runClear(t *testing.T, c *model.Cluster, members []string, s api.Server, pools []api.StoragePool, planOf func(c *model.Cluster) *plan.Plan, change ...func(first *fake.Node)) cleared {
	t.Helper()

	first, node := fake.NewNode(t), fake.NewNode(t)
	first.Handle("/1.0", listing(api.ServerStorageDriverInfo{Name: "zfs"}, api.ServerStorageDriverInfo{Name: "ceph", Remote: true}))
	first.Handle("/1.0/certificates", []api.Certificate{})
	first.Handle("/1.0/storage-pools", inCluster(api.StoragePoolStatusCreated, "bulk", "data", "fast", "local", "shared"))

	var listed []api.ClusterMember
	for _, name := range members {
		listed = append(listed, member(name, first, "Online", "Fully operational"))
	}

	first.Handle("/1.0/cluster/members", listed)

	for _, f := range change {
		f(first)
	}

	node.Handle("/1.0", s)
	node.Handle("/1.0/storage-pools", pools)

	for _, pool := range pools {
		node.HandleFunc("/1.0/storage-pools/"+pool.Name, func(*http.Request) (int, any) { return http.StatusOK, nil })
	}

	a, got := action(envTarget(t, []*fake.Node{first, node}))
	err := stepOf(t, planOf(at(at(c, "node-1", first), "node-3", node)), clearsNode3).Do(t.Context(), a)

	isDelete := func(r string) bool { return strings.HasPrefix(r, "DELETE ") }
	if slices.ContainsFunc(first.Requests(), isDelete) {
		t.Fatalf("node-1 saw %q, want no delete", first.Requests())
	}

	return cleared{node.Requests(), slices.DeleteFunc(node.Requests(), func(r string) bool { return !isDelete(r) }), got.said, err}
}

// clearJoin is runClear on the plan of node-3's join to node-1 from c, with others taking part, while node-3's own Incus isn't clustered.
func clearJoin(t *testing.T, c *model.Cluster, pools []api.StoragePool, others ...module.Module) cleared {
	t.Helper()

	return runClear(t, c, []string{"node-1"}, server("node-3", false), pools, func(c *model.Cluster) *plan.Plan {
		return joinPlan(c, cluster.JoinArgs{Node: "node-3"}, others...)
	})
}

// requireRefused fails the test unless a clear step deleted nothing and failed for good with want.
func requireRefused(t *testing.T, got cleared, want string) {
	t.Helper()

	if len(got.deleted) != 0 || len(got.said) != 0 || !plan.IsFinal(got.err) || got.err.Error() != want {
		t.Fatalf("the step sent %q, said %q and returned\n%v\nwant nothing sent or said and the final error\n%s", got.deleted, got.said, got.err, want)
	}
}

func TestClearDeletesAPoolOfTheClustersName(t *testing.T) {
	// The model has no pool of node-3, since the step goes by what it reads.
	got := clearJoin(t, twoPools(t), []api.StoragePool{zfsPool("local"), zfsPool("data")})
	if got.err != nil {
		t.Fatalf("Do: %v", got.err)
	}

	requireNames(t, "deletes", got.deleted, []string{"DELETE /1.0/storage-pools/data", "DELETE /1.0/storage-pools/local"})
	requireNames(t, "lines", got.said, []string{"deleted the pool data in node-3's own Incus", "deleted the pool local in node-3's own Incus"})
}

func TestClearLeavesAPoolTheClusterLacks(t *testing.T) {
	c := twoPools(t)
	pools := []api.StoragePool{zfsPool("bulk"), zfsPool("scratch"), zfsPool("used", "/1.0/instances/web")}

	// What the model has of node-3 decides nothing.
	cluster.From(c).OwnPools["node-3"] = []cluster.OwnPool{{Name: "data", Driver: "zfs"}}

	got := clearJoin(t, c, pools)
	if got.err != nil || len(got.deleted) != 0 || len(got.said) != 0 {
		t.Fatalf("the step sent %q, said %q and returned %v, want nothing", got.deleted, got.said, got.err)
	}
}

// A model that an earlier Virga recorded has no status of a pool for the cluster, so the plan counts each as one that the cluster has.
func TestClearLeavesAPoolThatIsPendingOnTheMember(t *testing.T) {
	for name, tc := range map[string]struct {
		lists []api.StoragePool
		want  []string
	}{
		"data Pending": {inCluster(api.StoragePoolStatusPending, "data"), nil},
		"no data":      {inCluster(api.StoragePoolStatusCreated, "local"), nil},
		"data Errored": {inCluster(api.StoragePoolStatusErrored, "data"), []string{"DELETE /1.0/storage-pools/data"}},
	} {
		c := twoPools(t)
		cluster.From(c).PoolStatuses = nil

		got := runClear(t, c, []string{"node-1"}, server("node-3", false), []api.StoragePool{zfsPool("data")}, func(c *model.Cluster) *plan.Plan {
			return joinPlan(c, cluster.JoinArgs{Node: "node-3"})
		}, func(first *fake.Node) { first.Handle("/1.0/storage-pools", tc.lists) })
		if got.err != nil {
			t.Errorf("with %s on the member, Do: %v", name, got.err)
		}

		requireNames(t, "deletes with "+name+" on the member", got.deleted, tc.want)
	}
}

// resumedBootstrap is the plan of a resumed bootstrap, built from c.
func resumedBootstrap(c *model.Cluster) *plan.Plan {
	p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}})
	p.SetResumed(true)
	cluster.Bootstrap.With(cluster.BootstrapArgs{}).Plan(p, c)

	return p
}

func TestClearOfABootstrapGoesByThePoolsThatItCreates(t *testing.T) {
	run := func(change ...func(first *fake.Node)) cleared {
		// The model is from before the cluster was formed, so it has no driver.
		c := nodes(3)
		c.Topology.Modules["cluster"] = withSection(t, poolsThatDiffer).Modules["cluster"]
		pools := []api.StoragePool{zfsPool("bulk"), zfsPool("data"), zfsPool("local")}

		return runClear(t, c, []string{"node-1"}, server("node-3", false), pools, resumedBootstrap, change...)
	}

	got := run()
	if got.err != nil {
		t.Fatalf("Do: %v", got.err)
	}

	requireNames(t, "deletes", got.deleted, []string{"DELETE /1.0/storage-pools/data"})

	got = run(func(first *fake.Node) { first.Handle("/1.0", listing()) })
	requireRefused(t, got, "node-3's own Incus has the pool data, which has the driver zfs, and Virga can't tell whether its deletion stays on node-3. Install node-3 again")
}

func TestClearDeletesNothingWhenTheDriversAreNotRead(t *testing.T) {
	var reads atomic.Int32

	got := runClear(t, twoPools(t), []string{"node-1"}, server("node-3", false), []api.StoragePool{zfsPool("data")}, func(c *model.Cluster) *plan.Plan {
		return joinPlan(c, cluster.JoinArgs{Node: "node-3"})
	}, func(first *fake.Node) {
		first.Handle("/1.0/certificates", []api.Certificate{certificate("node-3", api.CertificateTypeServer, "f3", first)})

		// The first read is the connection's.
		first.HandleFunc("/1.0", func(*http.Request) (int, any) {
			if reads.Add(1) == 1 {
				return http.StatusOK, listing(api.ServerStorageDriverInfo{Name: "zfs"})
			}

			return http.StatusInternalServerError, "boom"
		})
	})
	requireRefused(t, got, "boom")
}

func TestClearDeletesNothingWhenTheClustersPoolsAreNotRead(t *testing.T) {
	got := runClear(t, twoPools(t), []string{"node-1"}, server("node-3", false), []api.StoragePool{zfsPool("data")}, func(c *model.Cluster) *plan.Plan {
		return joinPlan(c, cluster.JoinArgs{Node: "node-3"})
	}, func(first *fake.Node) {
		first.Handle("/1.0/certificates", []api.Certificate{certificate("node-3", api.CertificateTypeServer, "f3", first)})
		first.HandleFunc("/1.0/storage-pools", func(*http.Request) (int, any) { return http.StatusInternalServerError, "boom" })
	})
	requireRefused(t, got, "boom")
}

func TestClearRefusesAPoolInUse(t *testing.T) {
	const begins = "node-3's own Incus has the pool data, which "

	for _, tc := range []struct {
		usedBy []string
		want   string
	}{
		{
			[]string{"/1.0/instances/web", "/1.0/storage-pools/data/volumes/custom/a", "/1.0/storage-pools/data/volumes/custom/b"},
			"the instance web and 2 volumes use. The join can't create the cluster's pool data over it. Delete them on node-3, or install the node again",
		},
		{
			[]string{"/1.0/instances/web", "/1.0/instances/web/snapshots/s1"},
			"the instance web uses. The join can't create the cluster's pool data over it. Delete it on node-3, or install the node again",
		},
		{
			[]string{"/1.0/images/f00?target=node-3", "/1.0/instances/web", "/1.0/instances/web?project=lab", "/1.0/profiles/default", "/1.0/storage-pools/data/buckets/logs?project=lab"},
			"the bucket lab/logs, the image f00, 2 instances and the profile default use. The join can't create the cluster's pool data over it. Delete them on node-3, or install the node again",
		},
	} {
		got := clearJoin(t, twoPools(t), []api.StoragePool{zfsPool("data", tc.usedBy...), zfsPool("local")})
		requireRefused(t, got, begins+tc.want)
	}
}

func TestClearRefusesAPoolOfAnotherModule(t *testing.T) {
	const want = "node-3's own Incus has the pool linstor, which the linstor module answers the join for. Virga doesn't delete it, since that can delete what the cluster has outside node-3. Install node-3 again"

	listed := twoPools(t)
	listed.Topology.Modules["cluster"] = withSection(t, `pools:
  - {name: data, driver: zfs, drives: [data]}
  - {name: linstor, driver: zfs, in_local: [node-1, node-2, node-3]}`).Modules["cluster"]
	givePool(cluster.From(listed), "linstor", api.StoragePoolStatusCreated, map[string]cluster.Pool{"node-1": createdFrom("local/linstor")})

	for name, c := range map[string]*model.Cluster{"outside the section": twoPools(t), "in the section too": listed} {
		t.Run(name, func(t *testing.T) {
			requireRefused(t, clearJoin(t, c, []api.StoragePool{zfsPool("data"), {Name: "linstor", Driver: "linstor"}}, answerer{name: "linstor"}), want)
		})
	}
}

// withShared is twoPools with the pool shared outside the section, whose driver the model has as one that isn't remote.
func withShared(t *testing.T, driver string) *model.Cluster {
	t.Helper()

	c := twoPools(t)
	givePool(cluster.From(c), "shared", api.StoragePoolStatusCreated, map[string]cluster.Pool{"node-1": createdFrom("shared")})
	cluster.From(c).Drivers["shared"] = cluster.Driver{Name: driver, Listed: true}

	return c
}

func TestClearRefusesAPoolOfARemoteDriver(t *testing.T) {
	const want = "node-3's own Incus has the pool shared, which has the driver ceph. Virga doesn't delete it, since that can delete what the cluster has outside node-3. Install node-3 again"

	shared := api.StoragePool{Name: "shared", Driver: "ceph"}
	requireRefused(t, clearJoin(t, withShared(t, "ceph"), []api.StoragePool{zfsPool("data"), shared}), want)

	// The driver comes before what uses the pool, since freeing the pool wouldn't help.
	shared.UsedBy = []string{"/1.0/instances/web"}
	requireRefused(t, clearJoin(t, withShared(t, "ceph"), []api.StoragePool{shared}), want)

	// No member lists linstor from LINSTOR's setup until its Incus restarts.
	shared = api.StoragePool{Name: "shared", Driver: "linstor"}
	requireRefused(t, clearJoin(t, withShared(t, "linstor"), []api.StoragePool{shared}), strings.Replace(want, "ceph", "linstor", 1))
}

func TestClearRefusesAPoolOfAnUnknownDriver(t *testing.T) {
	requireRefused(t, clearJoin(t, withShared(t, "truenas"), []api.StoragePool{zfsPool("data"), {Name: "shared", Driver: "truenas"}}),
		"node-3's own Incus has the pool shared, which has the driver truenas, and Virga can't tell whether its deletion stays on node-3. Install node-3 again")
}

// withFast is twoPools with the pool fast outside the section, which is a whole IncusOS pool on node-1.
func withFast(t *testing.T) *model.Cluster {
	t.Helper()

	c := twoPools(t)
	givePool(cluster.From(c), "fast", api.StoragePoolStatusCreated, map[string]cluster.Pool{"node-1": createdFrom("fast")})

	return c
}

func TestClearRefusesAPoolOnAWholePool(t *testing.T) {
	const want = "node-3's own Incus has the pool fast, whose source is the whole pool fast. Virga doesn't delete it, since nothing makes that pool again. Install node-3 again"

	requireRefused(t, clearJoin(t, withFast(t), []api.StoragePool{zfsPool("data"), ownPool("fast", "zfs", "fast")}), want)

	// The source comes before what uses the pool, since freeing the pool wouldn't help.
	requireRefused(t, clearJoin(t, withFast(t), []api.StoragePool{ownPool("fast", "zfs", "fast", "/1.0/instances/web")}), want)

	// The driver comes before the source.
	requireRefused(t, clearJoin(t, withFast(t), []api.StoragePool{ownPool("fast", "ceph", "fast")}),
		"node-3's own Incus has the pool fast, which has the driver ceph. Virga doesn't delete it, since that can delete what the cluster has outside node-3. Install node-3 again")

	// A path is the file or the disk of a whole pool.
	requireRefused(t, clearJoin(t, withFast(t), []api.StoragePool{zfsPool("data"), ownPool("fast", "zfs", "/var/lib/incus/disks/fast.img")}),
		strings.Replace(want, "whole pool fast", "whole pool /var/lib/incus/disks/fast.img", 1))
}

func TestClearRefusesAPoolOfAnyOtherDriver(t *testing.T) {
	run := func(fast api.StoragePool) cleared {
		return runClear(t, withFast(t), []string{"node-1"}, server("node-3", false), []api.StoragePool{zfsPool("data"), fast}, func(c *model.Cluster) *plan.Plan {
			return joinPlan(c, cluster.JoinArgs{Node: "node-3"})
		}, func(first *fake.Node) {
			first.Handle("/1.0", listing(api.ServerStorageDriverInfo{Name: "zfs"}, api.ServerStorageDriverInfo{Name: "lvm"}, api.ServerStorageDriverInfo{Name: "btrfs"}, api.ServerStorageDriverInfo{Name: "dir"}))
		})
	}

	const (
		begins = "node-3's own Incus has the pool fast, "
		ends   = ", and Virga can't tell what its deletion takes with it. Install node-3 again"
	)

	// A source that looks like a dataset changes nothing.
	for driver, source := range map[string]string{"lvm": "fast", "btrfs": "local/fast", "dir": "/srv/fast"} {
		requireRefused(t, run(ownPool("fast", driver, source)), begins+"which has the driver "+driver+ends)
	}

	// The driver comes before what uses the pool, since freeing the pool wouldn't help.
	requireRefused(t, run(ownPool("fast", "lvm", "fast", "/1.0/instances/web")), begins+"which has the driver lvm"+ends)
	requireRefused(t, run(ownPool("fast", "lvm", "")), begins+"and Virga can't tell what its source is. Install node-3 again")
}

func TestClearRefusesAPoolWithoutASource(t *testing.T) {
	requireRefused(t, clearJoin(t, withFast(t), []api.StoragePool{zfsPool("data"), {Name: "fast", Driver: "zfs"}}),
		"node-3's own Incus has the pool fast, and Virga can't tell what its source is. Install node-3 again")
}

func TestClearSkipsTheNodesPoolsOfAMember(t *testing.T) {
	got := runClear(t, twoPools(t), []string{"node-1", "node-3"}, server("node-3", true), []api.StoragePool{zfsPool("data")}, func(c *model.Cluster) *plan.Plan {
		return joinPlan(c, cluster.JoinArgs{Node: "node-3"})
	})
	if got.err != nil || len(got.asked) != 0 {
		t.Fatalf("node-3, a member already, saw %q, and the step returned %v, want nothing asked", got.asked, got.err)
	}
}

// A delete on a clustered Incus takes the pool from that whole cluster.
func TestClearRefusesANodeOfAnotherCluster(t *testing.T) {
	got := runClear(t, twoPools(t), []string{"node-1"}, server("node-3", true), []api.StoragePool{zfsPool("data")}, func(c *model.Cluster) *plan.Plan {
		return joinPlan(c, cluster.JoinArgs{Node: "node-3"})
	})
	requireRefused(t, got, "node-3 already belongs to another cluster")
}

func TestClearNamesThePoolsThatTheModelHas(t *testing.T) {
	const (
		certificates = "delete the server certificates named node-3 that an earlier join left in the cluster's trust store, with DELETE /1.0/certificates/<fingerprint>, "
		general      = certificates + "and each unused pool in node-3's own Incus that the cluster module answers the join for, with DELETE /1.0/storage-pools/<pool>. That destroys what is under the pool. Only a pool that has the driver zfs and a dataset as its source is deleted"
	)

	data, local := cluster.OwnPool{Name: "data", Driver: "zfs", Source: "data/incus"}, cluster.OwnPool{Name: "local", Driver: "zfs", Source: "local/incus"}

	for name, tc := range map[string]struct {
		pools   []cluster.OwnPool
		resumed bool
		want    string
	}{
		"no pool":                   {nil, false, general},
		"a pool the cluster lacks":  {[]cluster.OwnPool{{Name: "scratch", Driver: "zfs"}}, false, general},
		"data":                      {[]cluster.OwnPool{data, {Name: "scratch", Driver: "zfs"}}, false, certificates + "and the pool data in node-3's own Incus, with DELETE /1.0/storage-pools/<pool>. That destroys what is under the pool"},
		"data and local":            {[]cluster.OwnPool{data, local}, false, certificates + "and the pools data and local in node-3's own Incus, with DELETE /1.0/storage-pools/<pool>. That destroys what is under the pools"},
		"data in use beside local":  {[]cluster.OwnPool{{Name: "data", Driver: "zfs", Source: "data/incus", UsedBy: []string{"/1.0/instances/web"}}, local}, false, general},
		"data on ceph beside local": {[]cluster.OwnPool{{Name: "data", Driver: "ceph", Source: "data"}, local}, false, general},
		"data whole beside local":   {[]cluster.OwnPool{{Name: "data", Driver: "zfs", Source: "data"}, local}, false, general},
		"data on dir beside local":  {[]cluster.OwnPool{{Name: "data", Driver: "dir", Source: "/srv/data"}, local}, false, general},
		"data before a failed join": {[]cluster.OwnPool{data}, true, general},
	} {
		c := twoPools(t)
		cluster.From(c).OwnPools["node-3"] = tc.pools

		p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}})
		p.SetResumed(tc.resumed)
		cluster.Join.With(cluster.JoinArgs{Node: "node-3"}).Plan(p, c)

		got := stepOf(t, p, clearsNode3).Say
		if got != tc.want {
			t.Errorf("with %s in the model, the step says\n%s\nwant\n%s", name, got, tc.want)
		}
	}
}

func TestClearIsDoneWithoutAPoolInTheWay(t *testing.T) {
	done := stepOf(t, joinPlan(twoPools(t), cluster.JoinArgs{Node: "node-3"}, answerer{name: "linstor"}), clearsNode3).Done

	for _, tc := range []struct {
		pools []cluster.OwnPool // nil when they weren't read
		want  string            // "" when the step is done
	}{
		{[]cluster.OwnPool{}, ""},
		{[]cluster.OwnPool{{Name: "bulk", Driver: "zfs"}, {Name: "scratch", Driver: "zfs", UsedBy: []string{"/1.0/instances/web"}}}, ""},
		{[]cluster.OwnPool{{Name: "data", Driver: "zfs"}, {Name: "local", Driver: "zfs"}}, "node-3's own Incus has the pools data and local"},
		{[]cluster.OwnPool{{Name: "data", Driver: "zfs", UsedBy: []string{"/1.0/instances/web"}}}, "node-3's own Incus has the pool data"},
		{[]cluster.OwnPool{{Name: "data", Driver: "ceph"}, {Name: "linstor", Driver: "linstor"}}, "node-3's own Incus has the pools data and linstor"},
		{nil, "the pools in node-3's own Incus weren't read"},
	} {
		c := twoPools(t)

		delete(cluster.From(c).OwnPools, "node-3")

		if tc.pools != nil {
			cluster.From(c).OwnPools["node-3"] = tc.pools
		}

		requireCheck(t, done(c), tc.want)
	}

	// The model that Done judges can have another status of data than the plan's.
	c := twoPools(t)
	s := cluster.From(c)
	s.OwnPools["node-3"] = []cluster.OwnPool{{Name: "data", Driver: "zfs"}}
	s.PoolStatuses["data"] = api.StoragePoolStatusPending
	requireCheck(t, done(c), "")

	s.Pools, s.PoolStatuses, s.PoolsUnread = map[string]map[string]cluster.Pool{}, nil, "no route"
	requireCheck(t, done(c), "node-3's own Incus has the pool data")
}

func TestAResumedJoinDeletesThePoolThatTheFailedJoinLeft(t *testing.T) {
	members, node := fake.NewCluster(t, 2), fake.NewNode(t)
	answerJoining(t, node, cluster.Online, members...)

	var (
		tries atomic.Int32
		left  atomic.Bool // whether node has the pool data
	)

	node.HandleFunc("/1.0/storage-pools", func(*http.Request) (int, any) {
		if left.Load() {
			return http.StatusOK, []api.StoragePool{zfsPool("data")}
		}

		return http.StatusOK, []api.StoragePool{}
	})
	node.HandleFunc("/1.0/storage-pools/data", func(r *http.Request) (int, any) {
		left.Store(r.Method != http.MethodDelete)

		return http.StatusOK, nil
	})
	node.HandleFunc("/1.0/cluster", func(*http.Request) (int, any) {
		if tries.Add(1) == 1 {
			left.Store(true)

			return http.StatusInternalServerError, "boom"
		}

		return http.StatusAccepted, api.Operation{ID: "cluster", Class: api.OperationClassTask, Status: api.Running.String(), StatusCode: api.Running}
	})

	join := joinHome(t, node, members...)

	printed, id, err := join("", func(string) {})
	if err == nil || !strings.Contains(err.Error(), "step join node-3: boom") || !strings.Contains(printed, "step "+clearsNode3+": done already") {
		t.Fatalf("the join whose PUT /1.0/cluster fails = %v, having printed\n%s\nwant it to fail with boom and nothing to clear", err, printed)
	}

	printed, _, err = join(id, func(string) {})
	if err != nil || !strings.Contains(printed, "deleted the pool data in node-3's own Incus") || left.Load() {
		t.Fatalf("the resume = %v, having printed\n%s\nwant node-3 joined and the pool data deleted", err, printed)
	}
}
