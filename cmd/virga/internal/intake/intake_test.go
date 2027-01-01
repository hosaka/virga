package intake_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	osseed "github.com/lxc/incus-os/incus-osd/api/seed"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/cmd/virga/internal/intake"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/ovn"
	"hosaka.cc/virga/tofu"
	"hosaka.cc/virga/topology"
)

const (
	byID        = "/dev/disk/by-id/"
	virtualData = "scsi-0QEMU_QEMU_HARDDISK_incus_data"
)

// recorded is the model in file as an import reads its cluster: without a topology, and with empty parts of linstor and ovn where the file has none.
func recorded(t *testing.T, file string) *model.Cluster {
	t.Helper()

	codec := module.Codec([]module.Module{incusos.Module{}, cluster.Module{}, linstor.Module{}, ovn.Module{}, tofu.Module{}})
	codec["controller"] = tofu.Module{}.DecodePart // the example's own module, whose part is empty too

	c, err := model.Load("../../../../test/models/"+file, codec)
	if err != nil {
		t.Fatal(err)
	}

	c.Topology = nil

	if !c.HasPart("linstor") {
		c.SetPart("linstor", &linstor.State{})
	}

	if !c.HasPart("ovn") {
		c.SetPart("ovn", &ovn.State{})
	}

	return c
}

// withLINSTOR is the recorded cluster with LINSTOR, with what an earlier Virga didn't record: the IncusOS pool under each storage pool, and the place count.
func withLINSTOR(t *testing.T) *model.Cluster {
	t.Helper()

	c := recorded(t, "linstor.json")
	s := linstor.From(c)
	s.Settings = nil
	s.PlaceCounts = map[string]int{"remote": 2}

	for name, satellite := range s.Satellites {
		satellite.OSPools = map[string]string{"linstor": "linstor"}
		s.Satellites[name] = satellite
	}

	return c
}

// changeNode changes what the model has of IncusOS on node.
func changeNode(c *model.Cluster, node string, change func(n *incusos.Node)) {
	n := incusos.From(c).Nodes[node]
	n.Pools, n.Drives = slices.Clone(n.Pools), slices.Clone(n.Drives)
	change(&n)
	incusos.From(c).Nodes[node] = n
}

// changeMember changes what Incus lists for the member node.
func changeMember(c *model.Cluster, node string, change func(m *model.Member)) {
	m := c.Members[node]
	change(&m)
	c.Members[node] = m
}

// renamed gives the IncusOS pool name of every node the name to.
func renamed(c *model.Cluster, name, to string) {
	for node := range c.Members {
		changeNode(c, node, func(n *incusos.Node) {
			for i := range n.Pools {
				if n.Pools[i].Name == name {
					n.Pools[i].Name = to
				}
			}

			for i := range n.Drives {
				if n.Drives[i].MemberPool == name {
					n.Drives[i].MemberPool = to
				}
			}
		})
	}
}

// incusPool gives the cluster a zfs pool in place of the pool data, with the source of every member.
func incusPool(c *model.Cluster, name, source string) {
	delete(cluster.From(c).Drivers, "data")
	delete(cluster.From(c).Pools, "data")
	addPool(c, name, source)
}

// addPool gives the cluster a zfs pool more, with the source of every member.
func addPool(c *model.Cluster, name, source string) {
	s := cluster.From(c)
	s.Drivers[name] = cluster.Driver{Name: "zfs"}
	s.Pools[name] = map[string]cluster.Pool{}

	for node := range c.Members {
		s.Pools[name][node] = cluster.Pool{Status: "Created", Source: source}
	}
}

// plain is a node with an install drive, a domain and a time zone of its own.
func plain(_ context.Context, node string, _ []string) (incusos.Hardware, error) {
	return incusos.Hardware{Seeds: topology.Hardware{
		Install: &osseed.Install{Target: &osseed.InstallTarget{ID: "nvme-root-" + node}},
		Network: &osseed.Network{SystemNetworkConfig: osapi.SystemNetworkConfig{
			DNS:  &osapi.SystemNetworkDNS{Hostname: node, Domain: node + ".test"},
			Time: &osapi.SystemNetworkTime{Timezone: "Europe/" + node},
		}},
	}}, nil
}

// notAsked fails the test when the import reads a node.
func notAsked(t *testing.T) func(context.Context, string, []string) (incusos.Hardware, error) {
	t.Helper()

	return func(_ context.Context, node string, _ []string) (incusos.Hardware, error) {
		t.Errorf("the hardware of %s was read", node)

		return incusos.Hardware{}, nil
	}
}

func build(t *testing.T, c *model.Cluster) intake.Result {
	t.Helper()

	r, err := intake.Build(t.Context(), "lab", c, plain)
	if err != nil {
		t.Fatal(err)
	}

	return r
}

// requireRefused holds that the import refuses c without reading a node, for the reasons want alone and in their order.
func requireRefused(t *testing.T, c *model.Cluster, want ...string) {
	t.Helper()

	_, err := intake.Build(t.Context(), "lab", c, notAsked(t))
	if !errors.Is(err, intake.ErrRefused) {
		t.Fatalf("Build() = %v, want a refusal", err)
	}

	got := strings.Split(err.Error(), "\n")
	if !slices.Equal(got, append([]string{intake.ErrRefused.Error() + ":"}, want...)) {
		t.Fatalf("the refusal is\n%s\nwant the reasons\n%s", err, strings.Join(want, "\n"))
	}
}

func TestBuildFillsTheTopology(t *testing.T) {
	c := recorded(t, "clustered.json")
	changeMember(c, "node-2", func(m *model.Member) { m.Address = "10.171.0.12:9443" })
	changeMember(c, "node-3", func(m *model.Member) { m.Address = "[fd00::13]:8443" })

	got := build(t, c).Topology
	if got.Name != "lab" || got.Release != "" || got.Domain != "node-1.test" || got.Timezone != "Europe/node-1" {
		t.Errorf("the topology has the name %q, release %q, domain %q and time zone %q", got.Name, got.Release, got.Domain, got.Timezone)
	}

	if len(got.Nodes) != 3 {
		t.Fatalf("the topology has the nodes %+v, want three", got.Nodes)
	}

	for i, address := range []string{"10.171.0.11", "10.171.0.12:9443", "fd00::13"} {
		n := got.Nodes[i]
		name := []string{"node-1", "node-2", "node-3"}[i]

		if n.Name != name || n.Address != address || !slices.Equal(n.Drives, []topology.Drive{{Name: "data", ID: virtualData}}) {
			t.Errorf("node %d is %s at %q with the drives %+v, want %s at %q with the drive data", i, n.Name, n.Address, n.Drives, name, address)
		}

		if n.Hardware.Install == nil || n.Hardware.Install.Target.ID != "nvme-root-"+name || n.Hardware.Network.DNS.Domain != name+".test" {
			t.Errorf("the hardware of %s is %+v, want its own", name, n.Hardware)
		}
	}

	s, err := cluster.SettingsOf(got)
	if err != nil || !reflect.DeepEqual(s.Pools, []cluster.PoolSettings{{Name: "data", Driver: "zfs", Drives: []string{"data"}}}) {
		t.Errorf("the cluster section is %+v, %v, want the pool data", s, err)
	}
}

func TestBuildWithoutAPoolOfItsOwn(t *testing.T) {
	c := recorded(t, "clustered.json")
	delete(cluster.From(c).Drivers, "data")
	delete(cluster.From(c).Pools, "data")

	got := build(t, c)
	if len(got.Topology.Modules) > 0 || len(got.Report.Pools) > 0 {
		t.Errorf("the topology has the sections %v, and the report the pools %q, want none", got.Topology.Modules, got.Report.Pools)
	}
}

func TestBuildWithoutANetworkConfiguration(t *testing.T) {
	r, err := intake.Build(t.Context(), "lab", recorded(t, "clustered.json"), func(context.Context, string, []string) (incusos.Hardware, error) {
		return incusos.Hardware{Seeds: topology.Hardware{Network: &osseed.Network{}}}, nil
	})
	if err != nil || r.Topology.Domain != "" || r.Topology.Timezone != "UTC" {
		t.Fatalf("Build() = %+v, %v, want no domain and the time zone UTC", r.Topology, err)
	}
}

const (
	offline   = "node-2 is Offline, and every member must be Online. Run this command again when node-2 is Online"
	evacuated = "node-3 is Evacuated, and every member must be Online. Run this command again when node-3 is Online"
	forms     = ". Virga expects data/incus there, for a pool on the node's drives, or local/data, for a volume in the pool local of IncusOS"
)

func TestBuildRefusesAMemberThatIsNotOnline(t *testing.T) {
	c := recorded(t, "clustered.json")
	changeMember(c, "node-3", func(m *model.Member) { m.Status = model.Evacuated })
	requireRefused(t, c, evacuated)

	cluster.From(c).Pools["data"]["node-1"] = cluster.Pool{Status: "Created", Source: "tank/incus"}
	requireRefused(t, c, evacuated, "pool data has the source tank/incus on node-1"+forms)
}

// The member that isn't Online explains the missing reading, so no reason is made up from it.
func TestBuildRefusesAMemberThatIsOff(t *testing.T) {
	for what, unread := range map[string]func(c *model.Cluster){
		"the node": func(c *model.Cluster) {
			changeNode(c, "node-2", func(n *incusos.Node) { n.Unread = "no route to host" })
		},
		"the pool":       func(c *model.Cluster) { cluster.From(c).Pools["data"]["node-2"] = cluster.Pool{Unread: "timed out"} },
		"the pools":      func(c *model.Cluster) { cluster.From(c).PoolsUnread = "timed out" },
		"the controller": func(c *model.Cluster) { linstor.From(c).Controller.Unread = "timed out" },
	} {
		t.Run(what, func(t *testing.T) {
			c := withLINSTOR(t)
			changeMember(c, "node-2", func(m *model.Member) { m.Status = model.Offline })
			changeMember(c, "node-3", func(m *model.Member) { m.Status = model.Evacuated })
			cluster.From(c).Pools["data"]["node-1"] = cluster.Pool{Status: "Created", Source: "tank/incus"}
			unread(c)

			requireRefused(t, c, offline, evacuated)
		})
	}
}

func TestBuildCollectsEveryReason(t *testing.T) {
	c := withLINSTOR(t)
	cluster.From(c).Pools["data"]["node-1"] = cluster.Pool{Status: "Created", Source: "tank/incus"}
	cluster.From(c).Pools["data"]["node-3"] = cluster.Pool{Status: "Created", Source: "tank/incus"}
	delete(linstor.From(c).Satellites, "node-2")

	unlisted := linstor.Import(c).Refusals
	if len(unlisted) != 1 {
		t.Fatalf("linstor refuses with %v, want one reason", unlisted)
	}

	requireRefused(t, c,
		"pool data has the source tank/incus on node-1"+forms,
		"pool data has the source tank/incus on node-3"+forms,
		unlisted[0].Error(),
	)
}

func TestBuildRefusesADriveNameOfBothSections(t *testing.T) {
	c := withLINSTOR(t)
	renamed(c, "data", "fast_ssd")
	renamed(c, "linstor", "fast-ssd")
	incusPool(c, "fast_ssd", "fast_ssd/incus")

	for name, satellite := range linstor.From(c).Satellites {
		satellite.OSPools = map[string]string{"linstor": "fast-ssd"}
		linstor.From(c).Satellites[name] = satellite
	}

	why := " has a drive of the cluster section and a drive of the linstor section that would both have the name fastssd. A drive is named after the letters and digits of its IncusOS pool, so give one of the pools another name"
	requireRefused(t, c, "node-1"+why, "node-2"+why, "node-3"+why)
}

// The checks of the built topology are the ones that a bootstrap's gate runs, and their words are the refusal.
func TestBuildRefusesWhatVirgaRefuses(t *testing.T) {
	const (
		oneAddress = "topology: node-1 and node-2 have the same address 10.171.3.11:8443"
		noVolume   = ` has in_local, and its name must then be a letter, then letters, digits, "_", ".", ":" or "-"`
		section    = "topology lab: the section of module "
		onOnePool  = section + "linstor: pool bulk of module cluster and LINSTOR's storage would both be the IncusOS pool bulk on a member"
	)

	atOneAddress := func(c *model.Cluster) {
		changeMember(c, "node-2", func(m *model.Member) { m.Address = "10.171.3.11:8443" })
	}

	notVolumes := func(c *model.Cluster) {
		addPool(c, "2nd", "local/2nd")
		addPool(c, "3rd", "local/3rd")
	}

	bothOnBulk := func(c *model.Cluster) {
		for name, satellite := range linstor.From(c).Satellites {
			satellite.OSPools = map[string]string{"linstor": "bulk"}
			linstor.From(c).Satellites[name] = satellite
		}

		renamed(c, "data", "bulk")
		incusPool(c, "bulk", "bulk/incus")
	}

	for what, tc := range map[string]struct {
		change []func(c *model.Cluster)
		want   []string
	}{
		"two members at one address":               {[]func(*model.Cluster){atOneAddress}, []string{oneAddress}},
		"pools that no volume can be named after":  {[]func(*model.Cluster){notVolumes}, []string{section + "cluster: pool 2nd" + noVolume, section + "cluster: pool 3rd" + noVolume}},
		"a cluster pool on LINSTOR's IncusOS pool": {[]func(*model.Cluster){bothOnBulk}, []string{onOnePool}},
		"all of them, and a member that isn't Online": {
			[]func(*model.Cluster){atOneAddress, bothOnBulk, notVolumes, func(c *model.Cluster) {
				changeMember(c, "node-3", func(m *model.Member) { m.Status = model.Evacuated })
			}},
			[]string{evacuated, oneAddress, section + "cluster: pool 2nd" + noVolume, section + "cluster: pool 3rd" + noVolume, onOnePool},
		},
	} {
		t.Run(what, func(t *testing.T) {
			c := withLINSTOR(t)
			for _, change := range tc.change {
				change(c)
			}

			requireRefused(t, c, tc.want...)
		})
	}
}

func TestBuildFailsOnWhatWasNotRead(t *testing.T) {
	for what, tc := range map[string]struct {
		change func(c *model.Cluster)
		want   string
	}{
		"no cluster":      {func(c *model.Cluster) { c.Server = nil }, "no cluster is formed"},
		"the member list": {func(c *model.Cluster) { c.Server, c.MembersUnread = nil, "no quorum" }, "no quorum"},
		"a node":          {func(c *model.Cluster) { incusos.From(c).Nodes["node-2"] = incusos.Node{Unread: "timed out"} }, "IncusOS on node-2 couldn't be read: timed out"},
		"a missing node":  {func(c *model.Cluster) { delete(incusos.From(c).Nodes, "node-3") }, "the model has nothing on IncusOS on node-3"},
		"the pools":       {func(c *model.Cluster) { cluster.From(c).PoolsUnread = "timed out" }, "the storage pools of the cluster couldn't be read: timed out"},
		"a member's pool": {func(c *model.Cluster) { cluster.From(c).Pools["data"]["node-2"] = cluster.Pool{Unread: "timed out"} }, "pool data couldn't be read on node-2: timed out"},
		"the networks":    {func(c *model.Cluster) { cluster.From(c).NetworksUnread = "timed out" }, "the networks of the cluster couldn't be read: timed out"},
		"LINSTOR's lists": {func(c *model.Cluster) { linstor.From(c).Unread = "timed out" }, "timed out"},
		"the controller":  {func(c *model.Cluster) { linstor.From(c).Controller.Unread = "timed out" }, "timed out"},
		"node and network": {func(c *model.Cluster) {
			incusos.From(c).Nodes["node-1"], cluster.From(c).NetworksUnread = incusos.Node{Unread: "off"}, "timed out"
		}, "IncusOS on node-1 couldn't be read: off\nthe networks of the cluster couldn't be read: timed out"},
	} {
		c := withLINSTOR(t)
		tc.change(c)

		_, err := intake.Build(t.Context(), "lab", c, notAsked(t))
		if err == nil || errors.Is(err, intake.ErrRefused) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Build() without %s = %v, want an error with %q that is no refusal", what, err, tc.want)
		}
	}
}

func TestBuildFailsWhenANodeIsNotRead(t *testing.T) {
	failed := errors.New("node node-2: GET /1.0/system/network: no route answered")

	var asked []string

	_, err := intake.Build(t.Context(), "lab", recorded(t, "clustered.json"), func(ctx context.Context, node string, skip []string) (incusos.Hardware, error) {
		asked = append(asked, node)
		if node == "node-2" {
			return incusos.Hardware{}, failed
		}

		return plain(ctx, node, skip)
	})
	if !errors.Is(err, failed) || errors.Is(err, intake.ErrRefused) {
		t.Errorf("Build() = %v, want %v and no refusal", err, failed)
	}

	if !slices.Equal(asked, []string{"node-1", "node-2"}) {
		t.Errorf("the nodes %q were read, want none after the one that failed", asked)
	}
}

func TestBuildNamesTheModules(t *testing.T) {
	withoutKey := withLINSTOR(t)
	delete(withoutKey.Server.Config, "storage.linstor.controller_connection")
	linstor.From(withoutKey).Controller = linstor.Controller{}

	twoPools := withLINSTOR(t)
	cluster.From(twoPools).Drivers["other"] = cluster.Driver{Name: "linstor", Remote: true}

	both := withLINSTOR(t)
	ovn.From(both).Connection = "tcp:10.171.3.101:6641"

	satellite := []string{"incus-linstor"}

	for what, tc := range map[string]struct {
		c       *model.Cluster
		modules []string
		skip    []string // the applications that the hardware leaves out
	}{
		"a plain cluster":                {recorded(t, "clustered.json"), nil, nil},
		"a cluster with OVN":             {recorded(t, "ovn.json"), []string{"ovn"}, nil},
		"a cluster with LINSTOR":         {withLINSTOR(t), []string{"linstor"}, satellite},
		"a cluster with both":            {both, []string{"linstor", "ovn"}, satellite},
		"an application without LINSTOR": {withoutKey, []string{"linstor"}, nil},
		"two pools on LINSTOR":           {twoPools, []string{"linstor"}, nil},
	} {
		var skips [][]string

		r, err := intake.Build(t.Context(), "lab", tc.c, func(ctx context.Context, node string, skip []string) (incusos.Hardware, error) {
			skips = append(skips, skip)

			return plain(ctx, node, skip)
		})
		if err != nil {
			t.Errorf("%s: %v", what, err)

			continue
		}

		if !slices.Equal(r.Modules, tc.modules) {
			t.Errorf("%s has the modules %q, want %q", what, r.Modules, tc.modules)
		}

		if len(skips) != 3 || slices.ContainsFunc(skips, func(skip []string) bool { return !slices.Equal(skip, tc.skip) }) {
			t.Errorf("%s: the hardware was read without the applications %q, want %q for each node", what, skips, tc.skip)
		}

		_, section := r.Topology.Modules["linstor"]
		if section != (len(tc.skip) > 0) {
			t.Errorf("%s: a linstor section is %t", what, section)
		}
	}
}

func TestBuildNamesTheRelease(t *testing.T) {
	const empty = ". release in the topology is empty, so a copy installs the newest release. Set it to pin a copy to one release"

	c := recorded(t, "clustered.json")

	got := build(t, c).Report.Release
	if got != "the members run IncusOS 202612240411"+empty {
		t.Errorf("the line on the release is %q", got)
	}

	changeNode(c, "node-1", func(n *incusos.Node) { n.Release = "202612252003" })

	got = build(t, c).Report.Release
	if got != "the members run IncusOS 202612240411 on node-2 and node-3, 202612252003 on node-1"+empty {
		t.Errorf("the line on two releases is %q", got)
	}
}

func TestBuildReports(t *testing.T) {
	c := withLINSTOR(t)

	s := cluster.From(c)
	s.PhysicalNetworks, s.PhysicalParents = []string{"dmz", "uplink"}, nil
	s.Drivers["scratch"] = cluster.Driver{Name: "dir"}
	s.Pools["scratch"] = map[string]cluster.Pool{"node-1": {Source: "/a"}, "node-2": {Source: "/b"}, "node-3": {Source: "/b"}}
	s.Drivers["cache"] = cluster.Driver{Name: "zfs"}
	s.Pools["cache"] = map[string]cluster.Pool{}

	for i, node := range []string{"node-1", "node-2", "node-3"} {
		s.Pools["cache"][node] = cluster.Pool{Source: "local/cache"}

		changeNode(c, node, func(n *incusos.Node) {
			at := slices.IndexFunc(n.Pools, func(p incusos.Pool) bool { return p.Name == "local" })
			n.Pools[at].Volumes = []string{"cache"}
			n.Pools[at].Quotas = map[string]int64{"cache": int64(i+1) << 30}
		})
	}

	extra := linstor.From(c).Satellites["node-1"]
	extra.StoragePools = append(slices.Clone(extra.StoragePools), "slow")
	linstor.From(c).Satellites["node-1"] = extra

	r, err := intake.Build(t.Context(), "lab", c, func(ctx context.Context, node string, skip []string) (incusos.Hardware, error) {
		h, err := plain(ctx, node, skip)
		if node == "node-2" {
			h.Seeds.Provider = &osseed.Provider{SystemProviderConfig: osapi.SystemProviderConfig{Config: map[string]string{"token": incusos.LeftOut}}}
			h.LeftOut = []string{"provider.config.token"}
			h.Outside = []string{"logging.syslog.address"}
		}

		return h, err
	})
	if err != nil {
		t.Fatal(err)
	}

	notes := linstor.Import(c).Notes
	if len(notes) != 1 {
		t.Fatalf("linstor has the notes %q, want one", notes)
	}

	want := intake.Report{
		Nodes:   3,
		LeftOut: map[string][]string{"node-2": {"provider.config.token"}},
		Pools:   []string{"cache", "data", "remote"},
		LeftOutPools: []cluster.LeftOutPool{
			{Name: "remote", Driver: "linstor"},
			{Name: "scratch", Driver: "dir", Sources: map[string]string{"node-1": "/a", "node-2": "/b", "node-3": "/b"}},
		},
		LINSTOR: notes,
		Quotas: []string{
			"the volume cache in local on node-1 has a quota of 1GiB",
			"the volume cache in local on node-2 has a quota of 2GiB",
			"the volume cache in local on node-3 has a quota of 3GiB",
		},
		Release: r.Report.Release,
		LeftOutNetworks: []cluster.LeftOutNetwork{
			{Name: "dmz", Status: "Created", Parents: map[string]string{}, Unread: map[string]string{"node-1": "", "node-2": "", "node-3": ""}},
			{Name: "uplink", Status: "Created", Parents: map[string]string{}, Unread: map[string]string{"node-1": "", "node-2": "", "node-3": ""}},
		},
		Outside: map[string][]string{"node-2": {"logging.syslog.address"}},
	}

	if !reflect.DeepEqual(r.Report, want) {
		t.Errorf("the report is\n%+v\nwant\n%+v", r.Report, want)
	}

	plainReport := build(t, recorded(t, "clustered.json")).Report
	if len(plainReport.LeftOut)+len(plainReport.LeftOutPools)+len(plainReport.LeftOutNetworks)+len(plainReport.Outside)+len(plainReport.LINSTOR)+len(plainReport.Quotas) > 0 {
		t.Errorf("the report on a plain cluster is %+v, want nothing left out and no note", plainReport)
	}
}

// withUplink is clustered.json with the physical network uplink and its parent on node-1, node-2 and node-3.
func withUplink(t *testing.T, parents ...string) *model.Cluster {
	t.Helper()

	c := recorded(t, "clustered.json")
	s := cluster.From(c)
	s.PhysicalNetworks = []string{"uplink"}
	s.PhysicalParents = map[string]map[string]string{"uplink": {}}

	for i, parent := range parents {
		s.PhysicalParents["uplink"][fmt.Sprintf("node-%d", i+1)] = parent
	}

	return c
}

func TestBuildWritesTheNetworks(t *testing.T) {
	withoutPools := withUplink(t, "br0", "br0", "br0")
	cluster.From(withoutPools).Pools = nil

	for what, c := range map[string]*model.Cluster{"with a pool": withUplink(t, "br0", "br0", "br0"), "without a pool": withoutPools} {
		r := build(t, c)

		s, err := cluster.SettingsOf(r.Topology)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}

		want := []cluster.NetworkSettings{{Name: "uplink", Parent: "br0"}}
		if !reflect.DeepEqual(s.Networks, want) || len(r.Report.LeftOutNetworks) != 0 {
			t.Errorf("%s: the networks are %+v and those left out %+v, want %+v", what, s.Networks, r.Report.LeftOutNetworks, want)
		}
	}
}

func TestBuildNamesALeftOutNetwork(t *testing.T) {
	const (
		start = "the topology has no place for the physical network uplink, whose parent is "
		end   = ". Virga refuses a join to the cluster, and a virtual copy lacks the network\n"
	)

	unread := withUplink(t, "br0", "br0")
	cluster.From(unread).ParentsUnread = map[string]map[string]string{"uplink": {"node-3": "timed out"}}

	for want, c := range map[string]*model.Cluster{
		"br0 on node-1 and node-2 and bond0 on node-3":               withUplink(t, "br0", "br0", "bond0"),
		"br0 on node-1 and node-2 and not read on node-3: timed out": unread,
		"br0 on node-1 and node-2 and not read on node-3":            withUplink(t, "br0", "br0"),
	} {
		r := build(t, c)

		s, err := cluster.SettingsOf(r.Topology)
		if err != nil {
			t.Fatal(err)
		}

		got := printed(t, r.Report, intake.Code{Tracked: true})
		if len(s.Networks) != 0 || !strings.Contains(got, start+want+end) {
			t.Errorf("the networks are %+v and the output is\n%s\nwant no network and the line %q", s.Networks, got, start+want+end)
		}
	}
}

func TestBuildNamesANetworkThatIsNotCreated(t *testing.T) {
	const (
		start = "the topology has no place for the physical network uplink, which is Pending for the cluster. "
		end   = ". A virtual copy lacks the network\n"
	)

	unread := withUplink(t, "br0", "")
	cluster.From(unread).ParentsUnread = map[string]map[string]string{"uplink": {"node-3": "timed out"}}

	for want, c := range map[string]*model.Cluster{
		"Its parent is br0 on node-1 and isn't set on node-2 and node-3":                     withUplink(t, "br0", "", ""),
		"Its parent is br0 on node-1, isn't set on node-2 and not read on node-3: timed out": unread,
		"No member has a parent for it":                                                      withUplink(t, "", "", ""),
		"Its parent is br0 on node-2 and node-3 and isn't set on node-1":                     withUplink(t, "", "br0", "br0"),
		"Its parent isn't set on node-1 and node-2 and not read on node-3":                   withUplink(t, "", ""),
	} {
		cluster.From(c).NetworkStatuses = map[string]string{"uplink": "Pending"}

		got := printed(t, build(t, c).Report, intake.Code{Tracked: true})
		if !strings.Contains(got, start+want+end) {
			t.Errorf("the output is\n%s\nwant the line %q", got, start+want+end)
		}
	}
}

func TestBuildPassesItsOwnChecks(t *testing.T) {
	for what, c := range map[string]*model.Cluster{
		"clustered.json": recorded(t, "clustered.json"),
		"ovn.json":       recorded(t, "ovn.json"),
		"linstor.json":   withLINSTOR(t),
	} {
		r := build(t, c)

		// The checks compare a cluster with the topology that a model has without its hardware.
		c.Topology = r.Topology.WithoutHardware()

		checks := map[string]model.Check{"cluster.described": cluster.Described}
		if slices.Contains(r.Modules, "linstor") {
			checks["linstor.described"] = linstor.Described
		}

		for _, name := range slices.Sorted(maps.Keys(checks)) {
			err := checks[name](c)
			if err != nil {
				t.Errorf("%s of %s with the topology of the import: %v", name, what, err)
			}
		}
	}
}
