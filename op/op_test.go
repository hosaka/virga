package op_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
)

// stamp is a text type that parses only "noon".
type stamp struct {
	noon bool
}

func (s stamp) MarshalText() ([]byte, error) {
	if s.noon {
		return []byte("noon"), nil
	}

	return nil, nil
}

func (s *stamp) UnmarshalText(text []byte) error {
	if string(text) != "noon" {
		return fmt.Errorf("%q isn't noon", text)
	}

	s.noon = true

	return nil
}

type args struct {
	Member string   `arg:"member" help:"The member"`
	Force  bool     `flag:"force" help:"Go on anyway"`
	Count  int      `flag:"count"`
	Wipe   []string `flag:"wipe"`
	When   stamp    `flag:"when"`
}

func planNothing[A any](*plan.Plan, *model.Cluster, A) {}

var test = op.New(op.Spec[args]{Name: "test", Plan: planNothing[args]})

func parse(t *testing.T, base string, values map[string][]string) op.Intent {
	t.Helper()

	i, err := test.Parse(json.RawMessage(base), values)
	if err != nil {
		t.Fatalf("Parse(%s, %v) = %v", base, values, err)
	}

	return i
}

func TestArgs(t *testing.T) {
	want := []op.Arg{
		{Name: "member", Help: "The member", Positional: true},
		{Name: "force", Help: "Go on anyway", Bool: true},
		{Name: "count"},
		{Name: "wipe", List: true},
		{Name: "when"},
	}

	if !slices.Equal(test.Args(), want) {
		t.Errorf("Args() = %+v, want %+v", test.Args(), want)
	}
}

func TestParse(t *testing.T) {
	i := parse(t, "", map[string][]string{"member": {"node-1"}, "wipe": {"a:b", "c:d"}, "force": {"true"}})

	want := `{"member":"node-1","force":true,"count":0,"wipe":["a:b","c:d"],"when":""}`
	if string(i.JSON()) != want {
		t.Errorf("JSON() = %s, want %s", i.JSON(), want)
	}

	if i.Definition() != test {
		t.Errorf("Definition() = %v, want the operation it was parsed by", i.Definition())
	}
}

func TestParseOverBase(t *testing.T) {
	base := `{"member":"node-1","force":true,"count":0,"wipe":["a:b","c:d"],"when":""}`
	i := parse(t, base, map[string][]string{"wipe": {"x:y"}, "count": {"3"}})

	want := `{"member":"node-1","force":true,"count":3,"wipe":["x:y"],"when":""}`
	if string(i.JSON()) != want {
		t.Errorf("JSON() = %s, want %s", i.JSON(), want)
	}
}

func TestParseRefuses(t *testing.T) {
	member := []string{"node-1"}
	refused := []struct {
		name   string
		base   string
		values map[string][]string
		want   string // in the error
	}{
		{"no member", "", nil, "member"},
		{"a value of no argument", "", map[string][]string{"member": member, "nope": {"1"}}, "nope"},
		{"a base of no argument", `{"nope":1}`, map[string][]string{"member": member}, "nope"},
		{"a count that isn't a number", "", map[string][]string{"member": member, "count": {"x"}}, "count"},
		{"two counts", "", map[string][]string{"member": member, "count": {"1", "2"}}, "count"},
		{"a when that isn't noon", "", map[string][]string{"member": member, "when": {"dusk"}}, "when"},
		{"a force that isn't true or false", "", map[string][]string{"member": member, "force": {"yes"}}, "force"},
	}

	for _, tc := range refused {
		_, err := test.Parse(json.RawMessage(tc.base), tc.values)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Parse() = %v, want an error naming %q", tc.name, err, tc.want)
		}
	}
}

func TestWith(t *testing.T) {
	var (
		gotPlan    *plan.Plan
		gotCluster *model.Cluster
		gotArgs    args
	)

	o := op.New(op.Spec[args]{Name: "test", Plan: func(p *plan.Plan, c *model.Cluster, a args) {
		gotPlan, gotCluster, gotArgs = p, c, a
	}})

	a := args{Member: "node-1", Force: true, Count: 2, Wipe: []string{"a:b"}, When: stamp{noon: true}}
	p, c := plan.New(nil), model.New()
	o.With(a).Plan(p, c)

	if gotPlan != p || gotCluster != c || !reflect.DeepEqual(gotArgs, a) {
		t.Errorf("Plan got (%p, %p, %+v), want (%p, %p, %+v)", gotPlan, gotCluster, gotArgs, p, c, a)
	}

	want := o.With(a).JSON()

	i, err := o.Parse(want, nil)
	if err != nil {
		t.Fatalf("Parse(%s, nil) = %v", want, err)
	}

	if string(i.JSON()) != string(want) {
		t.Errorf("Parse(%s, nil).JSON() = %s", want, i.JSON())
	}
}

func TestCommandSpec(t *testing.T) {
	var gotArgs args

	remove := op.New(op.Spec[args]{Name: "remove", Command: "./remove.sh", Posts: func(a args) []model.NamedCheck {
		gotArgs = a

		return []model.NamedCheck{{Name: "gone", Check: func(*model.Cluster) error { return nil }}}
	}})

	if remove.Command() != "./remove.sh" {
		t.Errorf("Command() = %q, want ./remove.sh", remove.Command())
	}

	a := args{Member: "node-1"}
	p := plan.New(nil)
	remove.With(a).Plan(p, model.New())

	var posts []string
	for _, post := range p.Posts() {
		posts = append(posts, post.Name)
	}

	if len(p.Gates()) != 0 || len(p.Entries()) != 0 || !slices.Equal(posts, []string{"gone"}) || !reflect.DeepEqual(gotArgs, a) {
		t.Errorf("a command spec's plan for %+v = %d gates, %d entries, posts %q from %+v, want only the post gone", a, len(p.Gates()), len(p.Entries()), posts, gotArgs)
	}

	bare := op.New(op.Spec[args]{Name: "bare", Command: "./bare.sh"})
	p = plan.New(nil)
	bare.With(a).Plan(p, model.New())

	if len(p.Gates()) != 0 || len(p.Entries()) != 0 || len(p.Posts()) != 0 {
		t.Errorf("a command spec without Posts plans %d gates, %d entries and %d posts, want none", len(p.Gates()), len(p.Entries()), len(p.Posts()))
	}

	if test.Command() != "" {
		t.Errorf("Command() of a spec with a Plan = %q, want none", test.Command())
	}
}

func TestObserve(t *testing.T) {
	var (
		gotTarget  *module.Target
		gotCluster *model.Cluster
	)

	boom := errors.New("boom")
	observe := func(_ context.Context, target *module.Target, c *model.Cluster) error {
		gotTarget, gotCluster = target, c

		return boom
	}

	for _, s := range []op.Spec[args]{
		{Name: "planned", Plan: planNothing[args], Observe: observe},
		{Name: "commanded", Command: "./commanded.sh", Observe: observe},
	} {
		target, c := &module.Target{}, model.New()

		err := op.New(s).With(args{}).Observe(t.Context(), target, c)
		if !errors.Is(err, boom) || gotTarget != target || gotCluster != c {
			t.Errorf("%s: Observe() = %v and the spec's got (%p, %p), want boom and (%p, %p)", s.Name, err, gotTarget, gotCluster, target, c)
		}
	}

	err := test.With(args{}).Observe(t.Context(), &module.Target{}, model.New())
	if err != nil {
		t.Errorf("Observe() of a spec without one = %v, want nil", err)
	}
}

// newOf is a New of a spec named name with arguments A.
func newOf[A any](name string) func() {
	return func() {
		op.New(op.Spec[A]{Name: name, Plan: planNothing[A]})
	}
}

func TestNewPanics(t *testing.T) {
	panics := []struct {
		name  string
		build func()
		want  string // in the panic
	}{
		{"a field with no tag", newOf[struct{ Member string }]("t"), "Member"},
		{"a field with both tags", newOf[struct {
			Member string `arg:"member" flag:"member"`
		}]("t"), "Member"},
		{"a map field", newOf[struct {
			Labels map[string]string `flag:"labels"`
		}]("t"), "Labels"},
		{"two flags named x", newOf[struct {
			A string `flag:"x"`
			B string `flag:"x"`
		}]("t"), "B"},
		{"a flag named yes", newOf[struct {
			Sure bool `flag:"yes"`
		}]("t"), "Sure"},
		{"a positional list before a positional", newOf[struct {
			Members []string `arg:"members"`
			Pool    string   `arg:"pool"`
		}]("t"), "Members"},
		{"a tagged unexported field", newOf[struct {
			member string `arg:"member"` //nolint:revive // the mistake New refuses
		}]("t"), "member"},
		{"a positional bool", newOf[struct {
			Force bool `arg:"force"`
		}]("t"), "Force"},
		{"arguments that aren't a struct", newOf[string]("strings"), "strings"},
		{"neither Plan nor Command", func() { op.New(op.Spec[args]{Name: "noplan"}) }, "noplan"},
		{"both Plan and Command", func() { op.New(op.Spec[args]{Name: "twice", Plan: planNothing[args], Command: "./twice.sh"}) }, "twice"},
		{"Posts without Command", func() {
			op.New(op.Spec[args]{Name: "posts", Plan: planNothing[args], Posts: func(args) []model.NamedCheck { return nil }})
		}, "posts"},
		{"an empty Name", func() { op.New(op.Spec[args]{Plan: planNothing[args]}) }, "op_test.args"},
	}

	for _, tc := range panics {
		func() {
			defer func() {
				r := recover()
				if r == nil || !strings.Contains(fmt.Sprint(r), tc.want) {
					t.Errorf("%s: New panicked with %v, want a panic naming %q", tc.name, r, tc.want)
				}
			}()

			tc.build()
		}()
	}
}

// plain is a module that owns no operations.
type plain struct {
	module.Module
	name string
}

func (p plain) Name() string {
	return p.name
}

// owner is a module that owns operations.
type owner struct {
	plain
	ops []op.Definition
}

func (o owner) Operations() []op.Definition {
	return o.ops
}

func TestFind(t *testing.T) {
	remove := op.New(op.Spec[args]{Name: "remove", Plan: planNothing[args]})
	modules := []module.Module{plain{name: "incusos"}, owner{plain: plain{name: "cluster"}, ops: []op.Definition{test, remove}}}

	d, ok := op.Find(modules, "cluster.remove")
	if !ok || d != remove {
		t.Errorf("Find(cluster.remove) = %v, %v, want the remove operation", d, ok)
	}

	for _, name := range []string{"cluster.nope", "nope.remove", "remove", "incusos.remove"} {
		d, ok := op.Find(modules, name)
		if ok {
			t.Errorf("Find(%s) = %v, want nothing", name, d)
		}
	}
}

func TestOwnerOf(t *testing.T) {
	goA := op.New(op.Spec[args]{Name: "go", Plan: planNothing[args]})
	goB := op.New(op.Spec[args]{Name: "go", Plan: planNothing[args]})
	modules := []module.Module{
		plain{name: "incusos"},
		owner{plain: plain{name: "a"}, ops: []op.Definition{goA}},
		owner{plain: plain{name: "b"}, ops: []op.Definition{goB}},
	}

	for _, tc := range []struct {
		d    op.Definition
		want string
	}{{goA, "a"}, {goB, "b"}} {
		m, name, ok := op.OwnerOf(modules, tc.d)
		if !ok || m.Name() != tc.want || name != tc.want+".go" {
			t.Errorf("OwnerOf(%s's go) = %v, %q, %v, want %s and %s.go", tc.want, m, name, ok, tc.want, tc.want)
		}
	}

	m, name, ok := op.OwnerOf(modules, test)
	if ok {
		t.Errorf("OwnerOf(an operation no module lists) = %v, %q, want nothing", m, name)
	}
}

// opener is a module whose part in an operation has a hook that the modules named answerers answer.
type opener struct {
	plain
	answerers []string
}

func (o opener) TakesPartThrough(_ op.Definition, m module.Module) bool {
	return slices.Contains(o.answerers, m.Name())
}

func TestTakingPartThroughAnother(t *testing.T) {
	bootstrap := op.New(op.Spec[args]{
		Name:      "bootstrap",
		Plan:      planNothing[args],
		TakesPart: func(m module.Module) bool { return m.Name() == "storage" },
	})
	modules := []module.Module{
		plain{name: "controller"},
		opener{plain: plain{name: "storage"}, answerers: []string{"controller", "proxy"}},
		plain{name: "idle"},
		opener{plain: plain{name: "proxy"}, answerers: []string{"certificates", "storage"}},
		opener{plain: plain{name: "aside"}, answerers: []string{"idle"}},
		plain{name: "certificates"},
	}

	for _, tc := range []struct {
		d    op.Definition
		want []string
	}{
		{bootstrap, []string{"controller", "storage", "proxy", "certificates"}},
		{test, nil},
	} {
		var names []string
		for _, m := range op.TakingPart(modules, tc.d) {
			names = append(names, m.Name())
		}

		if !slices.Equal(names, tc.want) {
			t.Errorf("TakingPart(%s) = %q, want %q", tc.d.Name(), names, tc.want)
		}
	}
}

func TestWorking(t *testing.T) {
	alone := op.New(op.Spec[args]{Name: "alone", Plan: planNothing[args]})
	among := op.New(op.Spec[args]{Name: "among", Plan: planNothing[args], TakesPart: func(m module.Module) bool { return m.Name() == "owner" || m.Name() == "storage" }})
	modules := []module.Module{
		plain{name: "controller"},
		owner{plain: plain{name: "owner"}, ops: []op.Definition{alone, among}},
		plain{name: "idle"},
		opener{plain: plain{name: "storage"}, answerers: []string{"controller"}},
	}

	for _, tc := range []struct {
		d    op.Definition
		want []string
	}{
		{alone, []string{"owner"}},
		{among, []string{"controller", "owner", "storage"}},
	} {
		var names []string
		for _, m := range op.Working(modules, tc.d) {
			names = append(names, m.Name())
		}

		if !slices.Equal(names, tc.want) {
			t.Errorf("Working(%s) = %q, want %q", tc.d.Name(), names, tc.want)
		}
	}
}

// power is a module that powers its cluster off and on.
type power struct {
	plain
}

func (power) PowerOff() op.Intent {
	return nil
}

func (power) PowerOn() op.Intent {
	return nil
}

func TestPowerOf(t *testing.T) {
	first := power{plain: plain{name: "cluster"}}
	modules := []module.Module{plain{name: "incusos"}, first, power{plain: plain{name: "other"}}}

	p, ok := op.PowerOf(modules)
	if !ok || p != first {
		t.Errorf("PowerOf() = %v, %v, want the module cluster", p, ok)
	}

	p, ok = op.PowerOf([]module.Module{plain{name: "incusos"}})
	if ok {
		t.Errorf("PowerOf(no module with power) = %v, want nothing", p)
	}
}
