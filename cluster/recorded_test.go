package cluster_test

import (
	"strings"
	"testing"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// recorded is a model the system test TestCLI recorded of its virtual node.
func recorded(t *testing.T, file string) *model.Cluster {
	t.Helper()

	c, err := model.Load("../test/models/"+file, module.Codec([]module.Module{incusos.Module{}, cluster.Module{}}))
	if err != nil {
		t.Fatal(err)
	}

	return c
}

func TestChecksOnRecordedModels(t *testing.T) {
	installed := recorded(t, "installed.json")
	requireError(t, cluster.Healthy(installed), "no cluster is formed")

	n := cluster.From(installed).Nodes["node-1"]
	if n != (cluster.Node{Answers: true}) {
		t.Fatalf("node-1 on installed.json is %+v, want it answering and not clustered", n)
	}

	paused := recorded(t, "paused.json")

	n = cluster.From(paused).Nodes["node-1"]
	if n.Answers {
		t.Fatalf("node-1 answers on paused.json: %+v", n)
	}

	fallback := recorded(t, "fallback.json")

	// A refused connection is what tells a stopped Incus from a node that doesn't answer at all.
	n = cluster.From(fallback).Nodes["node-1"]
	if n.Answers || !strings.Contains(n.Unread, "connection refused") {
		t.Fatalf("node-1 on fallback.json is %+v, want its Incus stopped", n)
	}

	for file, c := range map[string]*model.Cluster{"installed.json": installed, "paused.json": paused, "fallback.json": fallback} {
		err := cluster.MemberIs("node-1", cluster.Online)(c)
		if err == nil || err.Error() != "node-1 isn't a member" {
			t.Fatalf("MemberIs(node-1, Online) on %s = %v, want node-1 isn't a member", file, err)
		}
	}
}
