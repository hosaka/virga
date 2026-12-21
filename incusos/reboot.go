package incusos

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
)

// rebootDeadline is how long each of the reboot's steps and waits may take. Tests shorten it.
var rebootDeadline = 15 * time.Minute

// bootMargin is how much later than in the plan's model a node has to have booted to count as rebooted, more than its boot's time jitters between two reads.
const bootMargin = time.Minute

// linstorApplication is the IncusOS application of LINSTOR, whose replicas nothing waits for yet.
const linstorApplication = "incus-linstor"

// RebootArgs are the arguments of virga incusos reboot.
type RebootArgs struct {
	Member string `arg:"member" help:"The member to reboot"`
}

// Rebooter is a module that takes part in a member's reboot, the update's as well as virga incusos reboot's.
type Rebooter interface {
	// BeforeReboot adds what the module does before the member is evacuated.
	BeforeReboot(p *plan.Plan, c *model.Cluster, a RebootArgs)
	// AfterReboot adds what the module does once the member is back, before it is restored.
	AfterReboot(p *plan.Plan, c *model.Cluster, a RebootArgs)
}

// Reboot reboots one member and brings back what ran on it.
var Reboot = op.New(op.Spec[RebootArgs]{
	Name:    "reboot",
	Summary: "Reboot one member and bring back what ran on it",
	Description: `Reboot one member and bring back what ran on it. Every other member has to be Online,
so the cluster never loses a second one. The member is evacuated through Incus, each
instance moving or stopping as its cluster.evacuate says, then rebooted through its own
IncusOS API, POST /1.0/system/:reboot. Once it has booted again, is ready and is back in
the cluster, the modules that take part do what they do after a reboot, and only then is
the member restored, since an instance can't start while its storage isn't ready. The
member is then Online, and every instance that ran on it runs again, on it or elsewhere.`,
	Examples: []string{"virga incusos reboot node-2", "virga incusos reboot node-2 --dry-run"},
	Plan:     planReboot,
	TakesPart: func(m module.Module) bool {
		_, ok := m.(Rebooter)

		return ok
	},
})

// planReboot reboots a.Member once it answers, every other member is online and no node runs LINSTOR.
func planReboot(p *plan.Plan, c *model.Cluster, a RebootArgs) {
	member := a.Member

	p.Gate(member+" is a member and answers", answers(p, member))
	p.Gate(othersOnlineName(member), othersOnline(member))
	p.Gate("no node runs "+linstorApplication, noLinstor)
	p.Post(member+" is online", hasStatus(member, model.Online))

	rebootEntries(p, c, a)
}

// rebootEntries adds one member's reboot: the hooks, the wait, evacuate, reboot, the wait, the hooks, restore.
func rebootEntries(p *plan.Plan, c *model.Cluster, a RebootArgs) {
	member := a.Member

	for _, h := range plan.Hooks[Rebooter](p) {
		h.BeforeReboot(p, c, a)
	}

	// Once member has booted again, nothing left of its reboot takes it down.
	p.Wait(plan.Wait{Name: othersOnlineName(member), Check: orRebooted(c, member, othersOnline(member)), Deadline: rebootDeadline})
	p.Step(evacuateStep(c, member))
	p.Step(rebootStep(c, member))
	p.Wait(plan.Wait{Name: member + " is ready and back in the cluster", Check: back(member), Deadline: rebootDeadline})

	for _, h := range plan.Hooks[Rebooter](p) {
		h.AfterReboot(p, c, a)
	}

	p.Step(restoreStep(c, member))
}

// evacuateStep evacuates member through the cluster's API, done once it is Evacuated or has booted again since c.
func evacuateStep(c *model.Cluster, member string) plan.Step {
	return plan.Step{
		Name: evacuateName(member),
		Say:  fmt.Sprintf("evacuate %s through Incus, POST /1.0/cluster/members/%s/state with action evacuate, each instance moving or stopping as its cluster.evacuate says", member, member),
		Do: func(ctx context.Context, a *plan.Action) error {
			return memberState(ctx, a, c, member, "evacuate")
		},
		Done:     orRebooted(c, member, hasStatus(member, model.Evacuated)),
		Deadline: rebootDeadline,
	}
}

// rebootStep reboots member through its IncusOS API, done once it has booted again.
func rebootStep(c *model.Cluster, member string) plan.Step {
	return plan.Step{
		Name: rebootName(member),
		Say:  fmt.Sprintf("reboot %s with POST /1.0/system/:reboot on its IncusOS API, done once it has booted again", member),
		Do: func(ctx context.Context, a *plan.Action) error {
			return RebootNode(ctx, a, c, member)
		},
		Done:     rebooted(c, member),
		Deadline: rebootDeadline,
	}
}

// restoreStep restores member through the cluster's API, done once it is Online and has booted again since c.
func restoreStep(c *model.Cluster, member string) plan.Step {
	return plan.Step{
		Name: "restore " + member,
		Say:  fmt.Sprintf("restore %s through Incus, action restore, which brings back what the evacuation moved or stopped", member),
		Do: func(ctx context.Context, a *plan.Action) error {
			return memberState(ctx, a, c, member, "restore")
		},
		Done:     restored(c, member),
		Deadline: rebootDeadline,
	}
}

// orRebooted holds once member has booted again since planned, else when check holds.
func orRebooted(planned *model.Cluster, member string, check model.Check) model.Check {
	again := rebooted(planned, member)

	return func(c *model.Cluster) error {
		if again(c) == nil {
			return nil
		}

		return check(c)
	}
}

// restored holds when member is Online and has booted again since planned, so a member the reboot hasn't reached isn't restored.
func restored(planned *model.Cluster, member string) model.Check {
	online, again := hasStatus(member, model.Online), rebooted(planned, member)

	return func(c *model.Cluster) error {
		err := online(c)
		if err != nil {
			return err
		}

		return again(c)
	}
}

// evacuateName is the name of the step that evacuates member.
func evacuateName(member string) string {
	return "evacuate " + member
}

// rebootName is the name of the step that reboots member.
func rebootName(member string) string {
	return "reboot " + member
}

// othersOnlineName is the name of the gate and the wait that every member but member is online.
func othersOnlineName(member string) string {
	return "every member but " + member + " is online"
}

// answers holds when member is a member and its node was read, or once an earlier run of p's operation began its reboot, since a resume may find it down.
func answers(p *plan.Plan, member string) model.Check {
	return func(c *model.Cluster) error {
		if p.Began(rebootName(member)) {
			return nil
		}

		_, ok := c.Members[member]
		if !ok {
			return fmt.Errorf("%s isn't a member of the cluster", member)
		}

		_, err := readOf(c, member)

		return err
	}
}

// othersOnline holds when every member but member is Online.
func othersOnline(member string) model.Check {
	return eachMember(func(c *model.Cluster, name string) error {
		if name == member {
			return nil
		}

		return online(c, name)
	})
}

// noLinstor holds when no node that was read has the application incus-linstor.
func noLinstor(c *model.Cluster) error {
	s := From(c)

	var nodes []string

	for _, name := range slices.Sorted(maps.Keys(s.Nodes)) {
		_, ok := s.Nodes[name].Applications[linstorApplication]
		if ok && s.Nodes[name].Unread == "" {
			nodes = append(nodes, name)
		}
	}

	if len(nodes) == 0 {
		return nil
	}

	verb := "run"
	if len(nodes) == 1 {
		verb = "runs"
	}

	return fmt.Errorf("%s %s %s, and this Virga has no linstor module to wait for its replicas, so nothing would wait for Synced before the next member goes down", strings.Join(nodes, ", "), verb, linstorApplication)
}

// hasStatus holds when member is a member with status.
func hasStatus(member string, status model.MemberStatus) model.Check {
	return func(c *model.Cluster) error {
		m, ok := c.Members[member]

		switch {
		case !ok:
			return fmt.Errorf("%s isn't a member of the cluster", member)
		case m.Status != status:
			return fmt.Errorf("%s is %s, not %s", member, m.Status, status)
		}

		return nil
	}
}

// rebooted holds when node was read and booted more than bootMargin after it had in planned.
func rebooted(planned *model.Cluster, node string) model.Check {
	before := From(planned).Nodes[node].Booted

	return func(c *model.Cluster) error {
		n, err := readOf(c, node)
		if err != nil {
			return err
		}

		if !n.Booted.After(before.Add(bootMargin)) {
			return fmt.Errorf("%s hasn't booted again: it booted at %s, within %s of its boot the plan saw at %s", node, n.Booted.Format(time.RFC3339), bootMargin, before.Format(time.RFC3339))
		}

		return nil
	}
}

// back holds when member's node was read and is ready, and member is Online or Evacuated.
func back(member string) model.Check {
	return func(c *model.Cluster) error {
		err := NodeReady(member)(c)
		if err != nil {
			return err
		}

		m, ok := c.Members[member]

		switch {
		case !ok:
			return fmt.Errorf("%s isn't a member of the cluster", member)
		case m.Status != model.Online && m.Status != model.Evacuated:
			return fmt.Errorf("%s is %s: %s", member, m.Status, m.Message)
		}

		return nil
	}
}
