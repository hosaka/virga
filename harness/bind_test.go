package harness

import (
	"encoding/json"
	"strings"
	"testing"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/env"
	"hosaka.cc/virga/runtime"
)

func TestBindingCarriers(t *testing.T) {
	e := &env.Env{Name: "lab"}

	got := carrierOf(Command("x.sh"), e)
	if got != (runtime.Command{Path: "x.sh"}) {
		t.Errorf("carrierOf(Command(x.sh)) = %#v, want runtime.Command{Path: x.sh}", got)
	}

	got = carrierOf(ByHand, e)
	if got != (runtime.ByHand{Env: e}) {
		t.Errorf("carrierOf(ByHand) = %#v, want runtime.ByHand on the environment", got)
	}

	got = carrierOf(nil, e)
	if got != nil {
		t.Errorf("carrierOf(nil) = %#v, want none", got)
	}
}

func TestResumeKeepsThePositionals(t *testing.T) {
	recorded := json.RawMessage(`{"node":"node-1","wipe":[]}`)

	err := samePositionals(recorded, cluster.Join.With(cluster.JoinArgs{Node: "node-2"}))
	if err == nil || !strings.Contains(err.Error(), "positional node") || !strings.Contains(err.Error(), `"node-2"`) {
		t.Errorf("samePositionals(node-2) = %v, want it refused naming the positional node and node-2", err)
	}

	err = samePositionals(recorded, cluster.Join.With(cluster.JoinArgs{Node: "node-1", Wipe: []string{"node-1:data"}}))
	if err != nil {
		t.Errorf("samePositionals(node-1 with a wipe) = %v, want it passed, since a flag may change", err)
	}
}
