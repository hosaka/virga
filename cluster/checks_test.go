package cluster_test

import (
	"cmp"
	"errors"
	"testing"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/model"
)

// healthy is a model of three members online with the pool data created on each.
func healthy() *model.Cluster {
	c := model.New()
	c.Server = &model.Server{Version: "7.8", Config: map[string]string{}}

	s := &cluster.State{Nodes: map[string]cluster.Node{}, Instances: []cluster.Instance{}, Pools: map[string]map[string]cluster.Pool{"data": {}}}

	for _, name := range []string{"node-1", "node-2", "node-3"} {
		c.Nodes[name] = model.Node{Address: name + ":8443"}
		c.Members[name] = model.Member{Address: name + ":8443", Status: model.Online, Message: "Fully operational"}
		s.Nodes[name] = cluster.Node{Answers: true, Clustered: true}
		s.Pools["data"][name] = cluster.Pool{Status: "Created"}
	}

	c.SetPart("cluster", s)

	return c
}

// requireError fails the test unless err's text is want.
func requireError(t *testing.T, err error, want string) {
	t.Helper()

	if err == nil || err.Error() != want {
		t.Fatalf("the check returned %v, want %q", err, want)
	}
}

// requireCheck fails the test unless err's text is want, or err is nil when want is "".
func requireCheck(t *testing.T, err error, want string) {
	t.Helper()

	if want != "" {
		requireError(t, err, want)
	} else if err != nil {
		t.Fatalf("the check returned %v, want it to hold", err)
	}
}

func setStatus(c *model.Cluster, name string, status model.MemberStatus, message string) {
	m := c.Members[name]
	m.Status, m.Message = status, message
	c.Members[name] = m
}

func TestHealthy(t *testing.T) {
	err := cluster.Healthy(healthy())
	if err != nil {
		t.Fatalf("Healthy on three members online: %v", err)
	}

	c := healthy()
	c.Server = nil
	requireError(t, cluster.Healthy(c), "no cluster is formed")

	c = healthy()
	setStatus(c, "node-3", cluster.Offline, "no heartbeat")
	requireError(t, cluster.Healthy(c), "node-3 is Offline: no heartbeat")

	c = healthy()
	cluster.From(c).Pools["data"]["node-2"] = cluster.Pool{Status: "Pending"}
	requireError(t, cluster.Healthy(c), "pool data is Pending on node-2")

	setStatus(c, "node-3", cluster.Offline, "no heartbeat")
	requireError(t, cluster.Healthy(c), "node-3 is Offline: no heartbeat, pool data is Pending on node-2")

	c = healthy()
	cluster.From(c).Unread = "no member of test answers"
	requireError(t, cluster.Healthy(c), "the cluster's instances and certificates weren't read: no member of test answers")

	c = healthy()
	cluster.From(c).PoolsUnread = "boom"
	requireError(t, cluster.Healthy(c), "the cluster's pools weren't read: boom")
}

func TestPoolSources(t *testing.T) {
	const (
		inLocal = `pools:
  - {name: data, driver: zfs, drives: [data], in_local: [node-2]}`
		withBulk = `pools:
  - {name: data, driver: zfs, drives: [data]}
  - {name: bulk, driver: zfs, in_local: [node-1, node-2, node-3], created_by: code}`
		differs     = "pool data has the source local/dta on node-2, and the topology gives it data/incus there"
		bulkDiffers = "pool bulk has the source local/blk on node-2, and the topology gives it local/bulk there"
	)

	from := func(status, source string) cluster.Pool { return cluster.Pool{Status: status, Source: source} }

	for name, tc := range map[string]struct {
		section string // "" for the recorded one
		change  func(c *model.Cluster, pools map[string]map[string]cluster.Pool)
		want    string // "" when the check holds
		healthy string // what Healthy says, "" for the same as want
	}{
		"as recorded": {},
		"another dataset than the topology's": {
			section: inLocal,
			change: func(_ *model.Cluster, pools map[string]map[string]cluster.Pool) {
				pools["data"]["node-2"] = from("Created", "local/dta")
			},
			want: "pool data has the source local/dta on node-2, and the topology gives it local/data there",
		},
		"the topology's source on each node": {
			section: inLocal,
			change: func(_ *model.Cluster, pools map[string]map[string]cluster.Pool) {
				pools["data"]["node-2"] = from("Created", "local/data")
			},
		},
		"no source": {
			change: func(_ *model.Cluster, pools map[string]map[string]cluster.Pool) {
				pools["data"]["node-2"] = from("Created", "")
			},
			want: "pool data on node-2 has no source in the model",
		},
		"two pools, two members": {
			section: withBulk,
			change: func(_ *model.Cluster, pools map[string]map[string]cluster.Pool) {
				pools["data"]["node-3"] = from("Created", "")
				pools["data"]["node-2"] = from("Created", "local/dta")
				pools["bulk"] = map[string]cluster.Pool{"node-1": from("Created", "bulk")}
			},
			want: "pool bulk has the source bulk on node-1, and the topology gives it local/bulk there, " + differs + ", pool data on node-3 has no source in the model",
		},
		"an unread entry": {
			change: func(_ *model.Cluster, pools map[string]map[string]cluster.Pool) {
				pools["data"]["node-2"] = cluster.Pool{Unread: "no route"}
			},
			healthy: "pool data on node-2 wasn't read: no route",
		},
		"the pools unread": {
			change: func(c *model.Cluster, _ map[string]map[string]cluster.Pool) {
				s := cluster.From(c)
				s.Pools, s.PoolsUnread = map[string]map[string]cluster.Pool{}, "no route"
			},
			healthy: "the cluster's pools weren't read: no route",
		},
		"a pool that the model lacks": {section: withBulk},
		"a pool that the section lacks": {
			change: func(_ *model.Cluster, pools map[string]map[string]cluster.Pool) {
				pools["local"] = map[string]cluster.Pool{"node-1": from("Created", "local/incus"), "node-2": from("Created", "")}
			},
		},
		"a pool that is Pending for the cluster": {
			section: withBulk,
			change: func(c *model.Cluster, _ map[string]map[string]cluster.Pool) {
				givePool(cluster.From(c), "bulk", "Pending", map[string]cluster.Pool{"node-1": from("Pending", ""), "node-2": from("Pending", "local/blk")})
			},
			healthy: "pool bulk is Pending on node-1, pool bulk is Pending on node-2",
		},
		"a pool that is Errored for the cluster and Pending on every member": {
			section: withBulk,
			change: func(c *model.Cluster, _ map[string]map[string]cluster.Pool) {
				givePool(cluster.From(c), "bulk", "Errored", map[string]cluster.Pool{"node-1": from("Pending", "local/bulk"), "node-2": from("Pending", "local/blk")})
			},
			want:    bulkDiffers,
			healthy: "pool bulk is Pending on node-1, pool bulk is Pending on node-2, " + bulkDiffers,
		},
		"a pool that is Pending on one member": {
			change: func(_ *model.Cluster, pools map[string]map[string]cluster.Pool) {
				pools["data"]["node-2"] = from("Pending", "local/dta")
			},
			want:    differs,
			healthy: "pool data is Pending on node-2, " + differs,
		},
		"a member that is Offline": {
			change: func(c *model.Cluster, pools map[string]map[string]cluster.Pool) {
				pools["data"]["node-2"] = from("Created", "local/dta")
				memberAs(c, "node-2", cluster.Offline, false)
			},
			want:    differs,
			healthy: "node-2 is Offline: no heartbeat, " + differs,
		},
		"a member that the topology lacks": {
			section: inLocal,
			change: func(c *model.Cluster, pools map[string]map[string]cluster.Pool) {
				pools["data"]["node-2"] = from("Created", "local/data")
				c.Members["node-9"] = model.Member{Status: cluster.Online}
				pools["data"]["node-9"] = from("Created", "local/data")
			},
		},
		"a member that the topology lacks, beside one that differs": {
			change: func(c *model.Cluster, pools map[string]map[string]cluster.Pool) {
				pools["data"]["node-2"] = from("Created", "local/dta")
				c.Members["node-9"] = model.Member{Status: cluster.Online}
				pools["data"]["node-9"] = from("Created", "")
			},
			want: differs,
		},
		"no topology": {
			change: func(c *model.Cluster, pools map[string]map[string]cluster.Pool) {
				pools["data"]["node-2"] = from("Created", "local/dta")
				c.Topology = nil
			},
		},
		"no section": {
			change: func(c *model.Cluster, pools map[string]map[string]cluster.Pool) {
				pools["data"]["node-2"] = from("Created", "local/dta")
				delete(c.Topology.Modules, "cluster")
			},
		},
		"a section that isn't valid": {
			section: "pools: [{name: data, driver: btrfs, drives: [data]}]",
			want:    `topology reference: the section of module cluster: pool data has driver "btrfs", and Virga creates zfs pools only`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := recorded(t, "clustered.json")
			if tc.section != "" {
				c.Topology = withSection(t, tc.section)
			}

			if tc.change != nil {
				tc.change(c, cluster.From(c).Pools)
			}

			requireCheck(t, cluster.PoolSources(c), tc.want)
			requireCheck(t, cluster.Healthy(c), cmp.Or(tc.healthy, tc.want))
		})
	}
}

func TestMemberIs(t *testing.T) {
	c := healthy()

	err := cluster.MemberIs("node-1", cluster.Online)(c)
	if err != nil {
		t.Fatalf("MemberIs(node-1, Online): %v", err)
	}

	requireError(t, cluster.MemberIs("node-1", cluster.Offline)(c), "node-1 is Online, not Offline")
	requireError(t, cluster.MemberIs("node-9", cluster.Online)(c), "node-9 isn't a member")
}

func TestChecksOfAnUnreadMemberList(t *testing.T) {
	planned := formed(nodes(3), "node-1", "node-2", "node-3")
	join := joinPlan(formed(nodes(3), "node-1", "node-2"), cluster.JoinArgs{Node: "node-3"})
	remove := removePlan(planned, "node-3")
	bootstrap := bootstrapPlan(nodes(3), cluster.BootstrapArgs{})
	powerOn := powerOnPlan(planned, cluster.PowerOnArgs{})

	c := listless(clustered(nodes(3), "node-3"))

	for name, check := range map[string]model.Check{
		"cluster.healthy":              cluster.Healthy,
		"the pools of a member":        cluster.PoolsCreatedOn("node-1"),
		"a join's cluster":             gateOf(t, join, "the cluster is formed"),
		"a join's node":                gateOf(t, join, "node node-3 can join"),
		"a join's release":             gateOf(t, join, "release of node-3"),
		"a join's cleared certificate": stepOf(t, join, "clear what an earlier join left of node-3").Done,
		"a removal's lost member":      gateOf(t, remove, "node-3 is lost"),
		"a removal's majority":         gateOf(t, remove, "the database keeps a majority without node-3"),
		"a removal":                    stepOf(t, remove, "remove node-3").Done,
		"a removal's certificate":      postOf(t, remove, "no trusted certificate is named node-3"),
		"a bootstrap's founder":        gateOf(t, bootstrap, "node-1 founds the cluster"),
		"a bootstrap's node":           gateOf(t, bootstrap, "node node-3 can cluster"),
		"a bootstrap's pools":          postOf(t, bootstrap, "every pool is created on every member"),
		"a power-on's cluster":         gateOf(t, powerOn, "the cluster is formed and its instances were read"),
		"a power-on's members":         waitOf(t, powerOn, "every member is online and answers for its pools").Check,
		"a power-on's infrastructure":  waitOf(t, powerOn, "every infrastructure instance is running").Check,
	} {
		err := check(c)
		if !errors.Is(err, model.ErrMembersUnread) {
			t.Errorf("%s with the member list unread = %v, want ErrMembersUnread", name, err)
		}
	}
}
