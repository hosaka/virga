//go:build system

package storage

import (
	"slices"
	"testing"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"
	"go.yaml.in/yaml/v4"

	"hosaka.cc/virga"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/harness"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/harnessenv"
	"hosaka.cc/virga/internal/install"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/test/suite"
	"hosaka.cc/virga/topology"
)

// section is the cluster section, whose pools are on drives of node-1 and in IncusOS's pool local on the others.
const section = `pools:
  - {name: data, driver: zfs, drives: [data], in_local: [node-2, node-3], local_quota: 2GiB}
  - {name: bulk, driver: zfs, drives: [bulk], in_local: [node-2, node-3], created_by: code}
`

// dataQuota is the section's local_quota of data, in bytes.
const dataQuota = 2147483648

// members are the nodes of the topology, and pools the Incus pools that the cluster ends up with.
var (
	members = []string{"node-1", "node-2", "node-3"}
	pools   = []string{"data", "bulk", "local"}
)

// sources are the source of each pool on each member. They are written out, so the test doesn't compare Virga's rule with itself.
var sources = map[string]map[string]string{
	"data":  {"node-1": "data/incus", "node-2": "local/data", "node-3": "local/data"},
	"bulk":  {"node-1": "bulk/incus", "node-2": "local/bulk", "node-3": "local/bulk"},
	"local": {"node-1": "local/incus", "node-2": "local/incus", "node-3": "local/incus"},
}

// storageTest is the cluster that TestClusterStorageNode's steps share, each working on what the ones before it left.
type storageTest struct {
	c *harness.Cluster
}

// TestClusterStorageNode bootstraps a cluster in which node-1 alone has drives, creates the pools that Virga leaves to the code, then loses node-3 and joins it again.
func TestClusterStorageNode(t *testing.T) {
	n := suite.Name(t)
	setup := virga.Setup{
		Modules:  suite.Modules(),
		Layers:   []layer.Layer{cluster.Clustered},
		Topology: storageTopology(t, n),
	}

	t.Setenv("VIRGA_ENV", n)

	s := &storageTest{c: harness.Start(t, setup, cluster.Clustered, nil)}

	suite.RunSteps(t, []suite.Step{
		{Name: "bootstrapped", Run: s.bootstrapped},
		{Name: "code", Run: s.code},
		{Name: "healthy", Run: s.healthy},
		{Name: "lost", Run: s.lost},
		{Name: "rejoined", Run: s.rejoined},
	})
}

// storageTopology is the reference topology under name with section, the drives data and bulk on node-1 and none on the others.
func storageTopology(t *testing.T, name string) *topology.Topology {
	t.Helper()

	var pooled any

	err := yaml.Unmarshal([]byte(section), &pooled)
	if err != nil {
		t.Fatalf("the cluster section: %v", err)
	}

	top := topology.Reference()
	top.Name = name
	top.Modules["cluster"] = pooled

	for i := range top.Nodes {
		top.Nodes[i].Drives = nil
	}

	top.Nodes[0].Drives = []topology.Drive{{Name: "data"}, {Name: "bulk"}}

	return top
}

// bootstrapped finds the pool data created, and of bulk the storage alone.
func (s *storageTest) bootstrapped(t *testing.T) {
	s.requirePool(t, "data", members...)

	names, err := s.incus(t).GetStoragePoolNames()
	if err != nil || slices.Contains(names, "bulk") {
		t.Fatalf("after the bootstrap the cluster has the pools %q, %v, want no bulk, which is left to the code", names, err)
	}

	s.requireVolume(t, "node-1", "bulk", "incus", 0)

	for _, node := range []string{"node-2", "node-3"} {
		s.requireVolume(t, node, "local", "data", dataQuota)
		s.requireVolume(t, node, "local", "bulk", 0)
	}
}

// code creates bulk and an Incus pool local through the API as a repository's code does.
func (s *storageTest) code(t *testing.T) {
	srv := s.incus(t)

	for _, pool := range []string{"bulk", "local"} {
		for _, member := range members {
			source := sources[pool][member]

			err := srv.UseTarget(member).CreateStoragePool(api.StoragePoolsPost{
				Name:           pool,
				Driver:         "zfs",
				StoragePoolPut: api.StoragePoolPut{Config: api.ConfigMap{"source": source}},
			})
			if err != nil {
				t.Fatalf("defining pool %s on %s with the source %s: %v", pool, member, source, err)
			}
		}

		err := srv.CreateStoragePool(api.StoragePoolsPost{Name: pool, Driver: "zfs"})
		if err != nil {
			t.Fatalf("creating pool %s, defined on every member: %v", pool, err)
		}
	}
}

func (s *storageTest) healthy(t *testing.T) {
	s.c.Eventually(t, cluster.Healthy)
	s.c.Check(t, cluster.PoolSources)

	for _, pool := range pools {
		s.requirePool(t, pool, members...)
	}
}

// lost kills node-3, removes it and installs it again.
func (s *storageTest) lost(t *testing.T) {
	s.c.Kill(t, "node-3")
	s.c.Eventually(t, cluster.MemberIs("node-3", cluster.Offline))
	s.c.Do(t, cluster.Remove.With(cluster.RemoveArgs{Member: "node-3"}))
	s.c.Reinstall(t, "node-3")

	err := install.Ready(t.Context(), harnessenv.Of(s.c), "node-3", nil)
	if err != nil {
		t.Fatalf("node-3 after its reinstall: %v", err)
	}
}

// rejoined joins node-3, which has no drive to wipe.
func (s *storageTest) rejoined(t *testing.T) {
	s.c.Do(t, cluster.Join.With(cluster.JoinArgs{Node: "node-3"}))
	s.c.Eventually(t, cluster.Healthy)

	for _, pool := range pools {
		s.requirePool(t, pool, "node-3")
	}

	s.requireVolume(t, "node-3", "local", "data", dataQuota)
}

// incus is a plain Incus client of node-1, which stays in the cluster.
func (s *storageTest) incus(t *testing.T) incus.InstanceServer {
	t.Helper()

	return suite.NodeClient(t, harnessenv.Of(s.c), "node-1")
}

// requirePool checks through Incus that the pool is Created on each of on, with its source there.
func (s *storageTest) requirePool(t *testing.T, name string, on ...string) {
	t.Helper()

	srv := s.incus(t)

	for _, member := range on {
		want := sources[name][member]

		pool, _, err := srv.UseTarget(member).GetStoragePool(name)
		if err != nil || pool.Status != api.StoragePoolStatusCreated || pool.Config["source"] != want {
			t.Fatalf("pool %s on %s is %+v, %v, want it Created with the source %s", name, member, pool, err, want)
		}
	}
}

// requireVolume checks through node's IncusOS API that its IncusOS pool has the volume with the quota in bytes, 0 for none.
func (s *storageTest) requireVolume(t *testing.T, node, pool, volume string, quota int) {
	t.Helper()

	storage := s.storage(t, node)

	i := slices.IndexFunc(storage.Config.Pools, func(p osapi.SystemStoragePool) bool { return p.Name == pool })
	if i < 0 {
		t.Fatalf("%s has the IncusOS pools %+v, want %s among them", node, storage.Config.Pools, pool)
	}

	volumes := storage.Config.Pools[i].Volumes

	j := slices.IndexFunc(volumes, func(v osapi.SystemStoragePoolVolume) bool { return v.Name == volume })
	if j < 0 || volumes[j].QuotaInBytes != quota {
		t.Fatalf("%s's IncusOS pool %s has the volumes %+v, want %s with the quota %d", node, pool, volumes, volume, quota)
	}
}

// storage is what node's IncusOS API says of its storage.
func (s *storageTest) storage(t *testing.T, node string) osapi.SystemStorage {
	t.Helper()

	var observed *model.Cluster

	s.c.Check(t, func(c *model.Cluster) error {
		observed = c

		return nil
	})

	var storage osapi.SystemStorage

	client, err := incusos.NodeClient(s.c.Target().To(observed, node), observed, node)
	if err == nil {
		err = client.Get(t.Context(), "/1.0/system/storage", &storage)
	}

	if err != nil {
		t.Fatalf("the storage of %s's IncusOS: %v", node, err)
	}

	return storage
}
