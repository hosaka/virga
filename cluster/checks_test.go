package cluster_test

import (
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

func TestMemberIs(t *testing.T) {
	c := healthy()

	err := cluster.MemberIs("node-1", cluster.Online)(c)
	if err != nil {
		t.Fatalf("MemberIs(node-1, Online): %v", err)
	}

	requireError(t, cluster.MemberIs("node-1", cluster.Offline)(c), "node-1 is Online, not Offline")
	requireError(t, cluster.MemberIs("node-9", cluster.Online)(c), "node-9 isn't a member")
}
