package module_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

// testModule is a module whose observer is a function of the model and what it kept, and whose part decodes to its name and the data.
type testModule struct {
	name    string
	reads   []string
	observe func(c *model.Cluster, kept json.RawMessage) (any, error)
}

func (m testModule) Name() string {
	return m.name
}

func (m testModule) Reads() []string {
	return m.reads
}

func (m testModule) Observe(_ context.Context, _ *module.Target, c *model.Cluster, kept json.RawMessage) (any, error) {
	return m.observe(c, kept)
}

func (m testModule) DecodePart(data []byte) (any, error) {
	return m.name + ":" + string(data), nil
}

func (m testModule) Checks() []model.NamedCheck {
	return nil
}

// plain is a module of that name with Name and Reads alone.
type plain string

func (p plain) Name() string {
	return string(p)
}

func (plain) Reads() []string {
	return nil
}

// checker is plain with a check.
type checker struct {
	plain
}

func (c checker) Checks() []model.NamedCheck {
	return []model.NamedCheck{{Name: c.Name() + ".fine"}}
}

func mod(name string, reads ...string) module.Module {
	return testModule{name: name, reads: reads}
}

// seeder is a module that seeds applications on node-1.
type seeder struct {
	testModule
	applications []string
}

func (s seeder) Seeds(_ *topology.Topology, node string) module.Seeds {
	if node != "node-1" {
		return module.Seeds{}
	}

	return module.Seeds{Applications: s.applications}
}

func names(modules []module.Module) []string {
	var out []string
	for _, m := range modules {
		out = append(out, m.Name())
	}

	return out
}

func TestOrder(t *testing.T) {
	ordered := []struct {
		list []module.Module
		want []string
	}{
		{[]module.Module{mod("b", "a"), mod("a"), mod("c")}, []string{"a", "b", "c"}},
		{[]module.Module{mod("a"), mod("b"), mod("c")}, []string{"a", "b", "c"}},
		{[]module.Module{mod("c", "b"), mod("b", "a"), mod("a")}, []string{"a", "b", "c"}},
	}

	for _, tc := range ordered {
		got, err := module.Order(tc.list)
		if err != nil || !slices.Equal(names(got), tc.want) {
			t.Fatalf("Order(%v) = %v, %v, want %v", names(tc.list), names(got), err, tc.want)
		}
	}

	refused := []struct {
		list []module.Module
		want []string
	}{
		{[]module.Module{mod("a", "x")}, []string{"a", "x"}},
		{[]module.Module{mod("a", "b"), mod("b", "a")}, []string{"cycle"}},
		{[]module.Module{mod("a"), mod("a")}, []string{"twice"}},
		{[]module.Module{mod("core")}, []string{"core"}},
		{[]module.Module{mod("")}, nil},
	}

	for _, tc := range refused {
		_, err := module.Order(tc.list)
		if err == nil {
			t.Fatalf("Order(%v) succeeded, want an error", names(tc.list))
		}

		for _, want := range tc.want {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("Order(%v) = %v, want an error containing %q", names(tc.list), err, want)
			}
		}
	}
}

func TestCodec(t *testing.T) {
	codec := module.Codec([]module.Module{mod("a"), plain("plain"), mod("b")})

	keys := slices.Sorted(maps.Keys(codec))
	if !slices.Equal(keys, []string{"a", "b", "plain"}) || codec["plain"] != nil {
		t.Fatalf("the codec's keys are %v with a decoder of plain %t, want [a b plain] and none", keys, codec["plain"] != nil)
	}

	for _, name := range []string{"a", "b"} {
		part, err := codec[name]([]byte("1"))
		if err != nil || fmt.Sprint(part) != name+":1" {
			t.Fatalf("codec[%s](1) = %v, %v, want %s:1", name, part, err, name)
		}
	}
}

func TestChecksOf(t *testing.T) {
	checks := module.ChecksOf(checker{"a"})
	if len(checks) != 1 || checks[0].Name != "a.fine" {
		t.Fatalf("ChecksOf() of a module with a check = %+v, want a.fine", checks)
	}

	checks = module.ChecksOf(plain("a"))
	if checks != nil {
		t.Fatalf("ChecksOf() of a module that isn't a Checker = %+v, want nil", checks)
	}
}

func TestSeedsOf(t *testing.T) {
	modules := []module.Module{
		seeder{testModule{name: "a"}, []string{"incus-linstor"}},
		mod("b"),
		seeder{testModule{name: "c"}, []string{"incus-linstor", "incus-ceph"}},
	}

	for node, want := range map[string][]string{"node-1": {"incus-linstor", "incus-ceph"}, "node-2": nil} {
		got := module.SeedsOf(modules, topology.Reference(), node).Applications
		if !slices.Equal(got, want) {
			t.Fatalf("SeedsOf(%s) has the applications %v, want %v", node, got, want)
		}
	}
}

// wired is a module that needs network interfaces on every node.
type wired struct {
	testModule
	interfaces []string
}

func (w wired) Seeds(*topology.Topology, string) module.Seeds {
	return module.Seeds{Interfaces: w.interfaces}
}

func TestSeedsOfHasEachInterfaceOnce(t *testing.T) {
	modules := []module.Module{
		wired{testModule{name: "a"}, []string{"br0"}},
		wired{testModule{name: "b"}, []string{"br0", "br1"}},
	}

	got := module.SeedsOf(modules, topology.Reference(), "node-1").Interfaces
	if !slices.Equal(got, []string{"br0", "br1"}) {
		t.Fatalf("SeedsOf has the interfaces %v, want [br0 br1]", got)
	}
}
