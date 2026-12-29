package cluster

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
)

// The deadlines of poweron, which tests shorten.
var (
	membersDeadline = 15 * time.Minute // every member online
	leaderStall     = 2 * time.Minute  // before the remedy
	restartSettle   = 10 * time.Minute // for a member whose Incus the remedy restarted
	infraDeadline   = 10 * time.Minute // every infrastructure instance running
	startDeadline   = 10 * time.Minute // a group of apps started
	startRetry      = 10 * time.Second // between tries of a start that failed
	startGrace      = 30 * time.Second // for a start that goes on after them
)

// resumeMay is what a resume may do about an app whose start it can't tell from someone else's, and the way out.
const resumeMay = "resume may take that start for someone else's and leave the app stopped. incus start starts it then"

// startsApps begins the name of each step that starts apps, and their priority ends it.
const startsApps = "start the apps of priority "

// leaderLost is the journal line of a member whose Incus stays stuck until it restarts.
const leaderLost = "Failed to get leader cluster member address"

// PowerOnArgs are the arguments of [PowerOn], which is the command virga
// cluster poweron.
type PowerOnArgs struct {
	// AllStopped is true for --all-stopped. The power-on then starts every
	// stopped app, and not only the apps on the list that the last
	// power-off kept.
	AllStopped bool `flag:"all-stopped" help:"Start every stopped app, not only those that the last power-off stopped"`
}

// PowerOner is a module that takes part in a power-on, which is the operation
// [PowerOn].
type PowerOner interface {
	// InfrastructureRunning adds to the plan p what the module does when
	// every instance of the infrastructure runs, before the first app
	// starts. The waits before it hold when every member is online, every
	// member reaches every other member, and every instance that a module
	// names with Infrastructure runs.
	//
	// Virga calls InfrastructureRunning while it makes the plan, and c is
	// the model that the plan is made from. Members can still be off in c.
	InfrastructureRunning(p *plan.Plan, c *model.Cluster, a PowerOnArgs)
}

// PowerOn is the operation behind virga cluster poweron. It starts the apps
// again after a power-off, when the cluster is ready for them. It doesn't power
// the machines on.
//
// Its plan has these parts, in this order:
//
//   - Virga waits until every member has the status Online and every storage
//     pool can be read on every member. If a member stays behind and its
//     journal shows that its Incus lost the leader of the cluster, Virga
//     restarts Incus on that member.
//   - Virga waits until every member reaches every other member.
//   - Virga waits until every instance runs that a module names with
//     [Infrastructure].
//   - Virga calls [PowerOner.InfrastructureRunning] of each module.
//   - The apps start that are on the list of the [Kept], those with the highest
//     boot.autostart.priority first. With AllStopped of [PowerOnArgs], every
//     stopped app starts.
//   - A step removes the list, but for the apps that are still to start.
//
// PowerOn.With(PowerOnArgs{}) returns the intent to run the operation, for a
// test. [Module.PowerOn] returns the same intent.
var PowerOn = op.New(powerOnSpec)

// powerOnSpec is what declares PowerOn: its help and its plan.
var powerOnSpec = op.Spec[PowerOnArgs]{
	Name:    "poweron",
	Summary: "Start the apps again after a power-off",
	Description: `Start the apps again after a power-off. Power the machines on yourself first, because
this command doesn't. For an environment, virga env start does both. Virga waits for the
members, and starts the apps once the cluster is ready for them.

Virga waits until:
  - every member is online, and every storage pool can be read on every member
  - every member can reach every other member
  - every infrastructure instance runs. These are the instances that the cluster itself
    needs, such as the controller of LINSTOR. Every other instance is an app

If a member isn't online or its pools can't be read, Virga reads the member's journal.
If it shows that Incus there lost the leader of the cluster, Virga restarts Incus on
that member. It restarts Incus on no other member.

Then Virga starts the apps on the list that the last virga cluster poweroff saved, those
with the highest boot.autostart.priority first. An app that starts comes off the list.
One that has the status Error, or that is still stopped as the power-off or a failed
start left it, stays on it for the next power-on.

Virga names the other stopped apps, and those that were started since the power-off, and
leaves them alone. With --all-stopped it starts every stopped app. If such a start fails
after Incus set the app's last_used_at, the app is added to the list, so that the next
power-on tries it again.`,
	Examples: []string{"virga cluster poweron", "virga cluster poweron --all-stopped"},
	Plan:     planPowerOn,
	TakesPart: func(m module.Module) bool {
		_, powersOn := m.(PowerOner)
		_, names := m.(Infrastructure)

		return powersOn || names
	},
}

// planPowerOn waits for every member, for them to reach each other and for the infrastructure, then starts the apps of its list by priority and clears the list a power-off kept. What that power-off noted as infrastructure is no app, since a module may name it only once it runs.
func planPowerOn(p *plan.Plan, c *model.Cluster, a PowerOnArgs) {
	p.Gate("the cluster is formed and its instances were read", formedAndRead)

	hasList := From(c).Kept != nil
	planned := keptIn(c)

	all := slices.DeleteFunc(apps(p, c), func(i Instance) bool {
		return slices.Contains(planned.Infrastructure, KeptInstance{Project: i.Project, Name: i.Name})
	})
	list := listOf(c, all, planned, a)
	toStart := starting(c, all, list)

	if !a.AllStopped && !hasList {
		p.Note("no list of apps a power-off stopped is kept, so none is started. --all-stopped starts every stopped app")
	}

	left := leftAlone(all, list, toStart)
	if len(left) > 0 {
		p.Note("stopped and left alone", left...)
	}

	switch {
	case formedAndRead(c) != nil:
		p.Summary("waits for every member, then starts the apps, which weren't read")
	case len(toStart) > 0:
		p.Summary("waits for every member, then starts " + numbered(len(toStart), "1 app", "%d apps"))
	default:
		p.Summary("waits for every member and starts no app")
	}

	p.Section("bring the members and the infrastructure back")

	p.Wait(membersOnline(c))
	p.Wait(plan.PeersWait())
	p.Wait(plan.Wait{Name: "every infrastructure instance is running", Check: infrastructureRunning(p, planned.Infrastructure), Deadline: infraDeadline, OnFailure: startInfrastructure})

	for _, h := range plan.Hooks[PowerOner](p) {
		h.InfrastructureRunning(p, c, a)
	}

	p.Section("start the apps")

	groups := byAutostartPriority(c, all, toStart)
	for _, priority := range slices.Backward(slices.Sorted(maps.Keys(groups))) {
		p.Step(startStep(c, planned, priority, groups[priority]))
	}

	if hasList || len(toStart) > 0 {
		p.Step(clearListStep(c))
	}

	p.Post("no app of its list is left to start", nothingLeftToStart(p, planned, toStart))
}

// AppStartsBegan reports whether an earlier run of the operation began a step
// that starts apps. p is the plan of a power-on. It reports false on the first
// run of the operation.
//
// AppStartsBegan looks for the steps that start apps among the entries of p.
// Virga adds those steps after it calls [PowerOner.InfrastructureRunning], so
// the hook itself always gets false. Call AppStartsBegan when the plan is
// complete, for example in the OnFailure of a [plan.Wait] that the hook adds.
func AppStartsBegan(p *plan.Plan) bool {
	return slices.ContainsFunc(p.Entries(), func(e plan.Entry) bool { return strings.HasPrefix(e.Name(), startsApps) && p.Began(e.Name()) })
}

// formedAndRead holds when the cluster is formed and its instances were read.
func formedAndRead(c *model.Cluster) error {
	err := formed(c)
	if err != nil {
		return err
	}

	return instancesRead(c)
}

// listOf is a power-on's list: what the power-off kept, or with --all-stopped every app of all that is Stopped, each with its LastUsed, and every other that isn't read yet, with none.
func listOf(c *model.Cluster, all []Instance, kept Kept, a PowerOnArgs) []StoppedApp {
	if !a.AllStopped {
		return kept.Stopped
	}

	var list []StoppedApp

	for _, i := range all {
		switch {
		case i.stopped():
			list = append(list, StoppedApp{Project: i.Project, Name: i.Name, LastUsed: i.LastUsed, AutostartPriority: i.AutostartPriority})
		case notReadYet(c, i):
			list = append(list, StoppedApp{Project: i.Project, Name: i.Name, AutostartPriority: i.AutostartPriority})
		}
	}

	return list
}

// starting are the entries of list a power-on starts: those that still count on the apps all, and the pending ones.
func starting(c *model.Cluster, all []Instance, list []StoppedApp) []StoppedApp {
	return slices.DeleteFunc(slices.Clone(list), func(e StoppedApp) bool {
		return !e.counts(instanceOf(all, e.Project, e.Name)) && !pending(c, all, e)
	})
}

// pending reports whether e's app in all isn't read yet.
func pending(c *model.Cluster, all []Instance, e StoppedApp) bool {
	i := instanceOf(all, e.Project, e.Name)

	return i != nil && notReadYet(c, *i)
}

// notReadYet reports whether Incus lists i in Error, as it does without its config or last_used_at when it can't reach its member, or i is on a member of c that isn't Online.
func notReadYet(c *model.Cluster, i Instance) bool {
	m, member := c.Members[i.Member]

	return i.inError() || member && m.Status != Online
}

// counting are the entries of list that still count on the apps all.
func counting(all []Instance, list []StoppedApp) []StoppedApp {
	return slices.DeleteFunc(slices.Clone(list), func(e StoppedApp) bool { return !e.counts(instanceOf(all, e.Project, e.Name)) })
}

// leftAlone are the stopped apps of all that toStart lacks, by project and name, each that list names marked as started since the power-off.
func leftAlone(all []Instance, list, toStart []StoppedApp) []string {
	var left []string

	for _, i := range all {
		if !i.stopped() || named(toStart, i) {
			continue
		}

		ref := i.ref()
		if named(list, i) {
			ref += " (started since the power-off)"
		}

		left = append(left, ref)
	}

	return left
}

// named reports whether list has an entry of i's project and name.
func named(list []StoppedApp, i Instance) bool {
	return slices.ContainsFunc(list, func(e StoppedApp) bool { return e.Project == i.Project && e.Name == i.Name })
}

// membersOnline is the wait for every member of c to be online and answer for its pools through the cluster.
func membersOnline(c *model.Cluster) plan.Wait {
	return plan.Wait{
		Name:     "every member is online and answers for its pools",
		Check:    everyMemberAnswers,
		Deadline: membersDeadline,
		Remedy:   restartRemedy(c),
		Stall:    leaderStall,
	}
}

// everyMemberAnswers holds when the members were read and memberAnswers holds for each.
func everyMemberAnswers(c *model.Cluster) error {
	members, err := c.MemberNames()
	if err != nil {
		return err
	}

	var errs []error
	for _, name := range members {
		errs = append(errs, memberAnswers(c, name))
	}

	return join(errs)
}

// memberAnswers holds when member is Online and each pool of c was read on it, so the cluster answers for it. Pools that couldn't be listed were read on no member. It leaves out what Incus says, a member's message with its last heartbeat's age and why a read failed, so a wait's report stays the same while nothing changes.
func memberAnswers(c *model.Cluster, member string) error {
	status := c.Members[member].Status
	if status != Online {
		return fmt.Errorf("%s is %s", member, status)
	}

	s := From(c)
	if s.PoolsUnread != "" {
		return fmt.Errorf("the pools on %s weren't read", member)
	}

	var errs []error

	for _, pool := range slices.Sorted(maps.Keys(s.Pools)) {
		p, read := s.Pools[pool][member]
		if !read || p.Unread != "" {
			errs = append(errs, fmt.Errorf("pool %s on %s wasn't read", pool, member))
		}
	}

	return join(errs)
}

// restartRemedy restarts Incus, through the IncusOS API, on each member of c whose journal shows it lost the leader, unless the wait's last model has it Online and answering for its pools. A member whose journal can't be read is passed over. It fixed something once it asked for a restart, answered or not.
func restartRemedy(c *model.Cluster) *plan.Remedy {
	return &plan.Remedy{
		Settle: restartSettle,
		Name:   "restart Incus where it lost the leader",
		Say:    fmt.Sprintf("restart Incus with POST /1.0/applications/incus/:restart on the IncusOS API of each member that isn't online or doesn't answer for its pools, and whose journal has %s", leaderLost),
		Do: func(ctx context.Context, a *plan.Action, last *model.Cluster) (bool, error) {
			var (
				fixed bool
				errs  []error
			)

			for _, member := range slices.Sorted(maps.Keys(c.Members)) {
				if last != nil && memberAnswers(last, member) == nil {
					continue
				}

				lines, err := incusos.Journal(ctx, a, c, member, "incus", 50)
				if err != nil || !slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, leaderLost) }) {
					continue
				}

				a.Say(fmt.Sprintf("restarting %s's Incus, its journal has %s", member, leaderLost))

				fixed = true

				err = incusos.RestartIncus(ctx, a, c, member)
				if err != nil {
					errs = append(errs, fmt.Errorf("%s: %w", member, err))
				}
			}

			return fixed, errors.Join(errs...)
		},
	}
}

// notRunning is the report on infrastructure of which an instance the cluster has doesn't run.
type notRunning struct{ error }

// Unwrap gives the report.
func (n notRunning) Unwrap() error {
	return n.error
}

// startInfrastructure is how to go on after report, "" when it names no instance that can be started.
func startInfrastructure(report error) string {
	_, startable := errors.AsType[notRunning](report)
	if !startable {
		return ""
	}

	return "Incus starts an instance with its member unless its boot.autostart is false. Start it with incus start and resume the operation"
}

// infrastructureRunning holds when the cluster's instances were read, every instance a module of p names as infrastructure runs and so does each of kept that the cluster still has.
func infrastructureRunning(p *plan.Plan, kept []KeptInstance) model.Check {
	return func(c *model.Cluster) error {
		err := formedAndRead(c)
		if err != nil {
			return err
		}

		var (
			errs []error
			down bool // one is there and doesn't run
		)

		for _, h := range plan.Hooks[Infrastructure](p) {
			for _, i := range h.Infrastructure(c) {
				now := instanceOf(From(c).Instances, i.Project, i.Name)

				switch {
				case now == nil:
					errs = append(errs, fmt.Errorf("%s isn't in the cluster", i.ref()))
				case !IsRunning(now.Status):
					down = true
					errs = append(errs, fmt.Errorf("%s is %s", i.ref(), now.Status))
				}
			}
		}

		named := infrastructureNames(p, c)

		for _, k := range kept {
			now := instanceOf(From(c).Instances, k.Project, k.Name)
			if now != nil && !named[now.ref()] && !IsRunning(now.Status) {
				down = true
				errs = append(errs, fmt.Errorf("%s is %s", now.ref(), now.Status))
			}
		}

		if down {
			return notRunning{join(errs)}
		}

		return join(errs)
	}
}

// byAutostartPriority are the entries of list by boot.autostart.priority, 0 when it isn't a number: their app's in all, or the one a pending entry kept.
func byAutostartPriority(c *model.Cluster, all []Instance, list []StoppedApp) map[int][]StoppedApp {
	groups := map[int][]StoppedApp{}

	for _, e := range list {
		value := e.AutostartPriority
		if !pending(c, all, e) {
			value = instanceOf(all, e.Project, e.Name).AutostartPriority
		}

		priority := number(value, 0)
		groups[priority] = append(groups[priority], e)
	}

	return groups
}

// startStep starts the apps of group that still count when it begins, all at once, reached at c's members, each by the entry kept now where that isn't the one planned has.
func startStep(c *model.Cluster, planned Kept, priority int, group []StoppedApp) plan.Step {
	names := make([]string, len(group))
	for n, e := range group {
		names[n] = e.ref()
	}

	members := memberAddresses(c)

	return plan.Step{
		Name:  startsApps + strconv.Itoa(priority),
		Say:   fmt.Sprintf("start %s at once with PUT /1.0/instances/<name>/state, those still stopped as the power-off or a failed start left them, trying a start that fails again every %s within %s", strings.Join(names, ", "), startRetry, startDeadline),
		Again: true,
		Do: func(ctx context.Context, a *plan.Action) error {
			kept, err := keptNow(ctx, a)
			if err != nil {
				return err
			}

			srv, _, err := reach(ctx, a.Target, members)
			if err != nil {
				return err
			}

			picked, err := pick(a, srv, entriesNow(planned, kept, group))
			if err != nil {
				return err
			}

			started, errs := make([]StoppedApp, len(picked)), make([]error, len(picked))

			var wg sync.WaitGroup
			for n, e := range picked {
				wg.Go(func() { started[n], errs[n] = startApp(ctx, a, srv.UseProject(e.Project), e) })
			}

			wg.Wait()

			var failed, changed []StoppedApp

			for n, e := range picked {
				switch {
				case errs[n] != nil:
					failed = append(failed, e)
				case !started[n].LastUsed.Equal(e.LastUsed):
					changed = append(changed, started[n])
				}
			}

			if len(failed) == 0 {
				// The step has done its work, so an entry that can't be kept doesn't fail it.
				err = keepEntries(a, kept, changed)
				if err != nil {
					a.Say(err.Error())
				}

				return nil
			}

			read, err := changedSince(ctx, a, members, failed)

			return errors.Join(append(errs, err, keepEntries(a, kept, append(changed, read...)))...)
		},
	}
}

// changedSince are the entries of failed whose app has another last_used_at, with that one, read through members. Each entry counted before its start, so the start is what changed it. It fails for each app that can't be read.
func changedSince(ctx context.Context, a *plan.Action, members []string, failed []StoppedApp) ([]StoppedApp, error) {
	read, err := readEach(ctx, a.Target, members, refsOf(failed))
	if err != nil {
		return nil, staleEntries(failed, "couldn't be read after the start", err)
	}

	var (
		changed []StoppedApp
		errs    []error
	)

	for _, e := range failed {
		now := read[instanceRef{e.Project, e.Name}]
		after := e.usedAt(now.instance.LastUsed)

		switch {
		case api.StatusErrorCheck(now.err, http.StatusNotFound):
		case now.err != nil:
			errs = append(errs, staleEntries([]StoppedApp{e}, "couldn't be read after the start", now.err))
		case !after.LastUsed.Equal(e.LastUsed):
			changed = append(changed, after)
		}
	}

	return changed, errors.Join(errs...)
}

// keepEntries keeps kept with changed in it, and nothing when changed is empty.
func keepEntries(a *plan.Action, kept Kept, changed []StoppedApp) error {
	if len(changed) == 0 {
		return nil
	}

	err := a.Keep(moduleName, kept.with(changed))
	if err != nil {
		return staleEntries(changed, "couldn't be kept with a new last_used_at", err)
	}

	return nil
}

// staleEntries is the error of apps whose entries stay as they were after a start, since they couldn't be read or kept for reason, and what follows from it.
func staleEntries(list []StoppedApp, what string, reason error) error {
	refs := make([]string, len(list))
	for n, e := range list {
		refs[n] = e.ref()
	}

	return fmt.Errorf("%s %s: %w. A %s", strings.Join(refs, ", "), what, reason, resumeMay)
}

// memberAddresses are the addresses of c's members, the Online ones first, each by name. Every member is online once poweron's first wait holds.
func memberAddresses(c *model.Cluster) []string {
	addresses := onlineMembers(c)

	for _, name := range slices.Sorted(maps.Keys(c.Members)) {
		if c.Members[name].Status != Online {
			addresses = append(addresses, c.Nodes[name].Address)
		}
	}

	return addresses
}

// pick are the entries of group that still count as srv reads their instance now, each with its app's last_used_at. Each it leaves that doesn't run gets a line that says why.
func pick(a *plan.Action, srv incus.InstanceServer, group []StoppedApp) ([]StoppedApp, error) {
	var picked []StoppedApp

	for _, e := range group {
		now, _, err := srv.UseProject(e.Project).GetInstance(e.Name)

		switch {
		case api.StatusErrorCheck(err, http.StatusNotFound):
			leftGone(a, e)

			continue
		case err != nil:
			return nil, fmt.Errorf("%s: %w", e.ref(), answered(nil, err))
		}

		i := Instance{Project: e.Project, Name: e.Name, Status: now.Status, LastUsed: now.LastUsedAt}

		switch {
		case e.counts(&i):
			e.LastUsed = i.LastUsed
			picked = append(picked, e)
		case i.stopped():
			a.Say(fmt.Sprintf("left alone: %s, it was started since the power-off", e.ref()))
		case !IsRunning(i.Status):
			a.Say(fmt.Sprintf("left alone: %s, it is %s", e.ref(), i.Status))
		}
	}

	return picked, nil
}

// startApp starts e's instance, trying again every startRetry while a start fails and the instance is there and doesn't run, each try within what is left of startDeadline, and waits startGrace more for the end of a last start that got no answer. It is e, with the last_used_at of an app that runs though Incus didn't say that its start worked. Its error is what Incus last answered a start, else the last start's error, and says when that start may go on.
func startApp(ctx context.Context, a *plan.Action, srv incus.InstanceServer, e StoppedApp) (StoppedApp, error) {
	end := time.Now().Add(startDeadline)

	var (
		said error
		last incus.Operation // of the last start that may go on, nil when its request got no answer
		open bool            // whether there is such a start
	)

	for {
		o, err := sendState(ctx, srv, e.Name, api.InstanceStatePut{Action: "start"}, time.Until(end))

		switch {
		case mayGoOn(o, err):
			last, open = o, true
		case o != nil:
			// Incus ends a start only after the one before it.
			open = false
		}

		over := time.Until(end) < startRetry
		if over && open {
			o, err = last, endOfStart(ctx, srv, e.Name, last, err)
			open = mayGoOn(o, err)
		}

		if plan.IsFinal(err) {
			said = err
		}

		if err == nil || ctx.Err() != nil {
			return e, err
		}

		now, _, unread := srv.GetInstance(e.Name)

		switch {
		case unread == nil && IsRunning(now.Status):
			return e.usedAt(now.LastUsedAt), nil
		case gone(srv, e.Name):
			leftGone(a, e)

			return e, nil
		case over && open:
			return e, fmt.Errorf("%s: %w. Incus didn't say that its last start ended, so a %s", e.ref(), cmp.Or(said, err), resumeMay)
		case over:
			return e, fmt.Errorf("%s: %w", e.ref(), cmp.Or(said, err))
		}

		select {
		case <-ctx.Done():
			return e, ctx.Err()
		case <-time.After(startRetry):
		}
	}
}

// endOfStart waits up to startGrace for the start o of instance name to end, asking again every stopRead while no answer comes, and is how it ended. Of a start whose request got no answer, o is nil and unanswered its error, which stays while the instance doesn't run.
func endOfStart(ctx context.Context, srv incus.InstanceServer, name string, o incus.Operation, unanswered error) error {
	end := time.Now().Add(startGrace)

	for {
		err := unanswered
		if o != nil {
			err = wait(ctx, o, time.Until(end))
		}

		if !mayGoOn(o, err) || runs(srv, name) || time.Until(end) <= 0 {
			return err
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(stopRead, time.Until(end))):
		}
	}
}

// mayGoOn reports whether a state change may go on by what Incus answered: o is its operation, nil when its request failed, and err how it ended. One whose request never left or was refused began nothing, and an operation that Incus no longer has is over. An error from 500 up can be of a member that passed the request on and lost the answer.
func mayGoOn(o incus.Operation, err error) bool {
	status, refused := api.StatusErrorMatch(err)

	switch {
	case err == nil:
		return false
	case o != nil:
		return !o.Get().StatusCode.IsFinal() && status != http.StatusNotFound
	case refused:
		return status >= http.StatusInternalServerError
	default:
		return !undialed(err)
	}
}

// undialed reports whether err is that no connection was made, so the request never left.
func undialed(err error) bool {
	failed, ok := errors.AsType[*net.OpError](err)

	return ok && failed.Op == "dial"
}

// StartInstance starts the instance i unless it runs already. It is made for
// the Do of a step, and a is the action of that step. Only the Project and the
// Name of i count.
//
// StartInstance connects to the first member of c that answers at its own
// address, and it tries the members with the status Online first. It asks Incus
// for the start once and waits up to ten minutes for the start to end.
//
// asked says whether StartInstance asked Incus for the start. It is false when
// the instance ran already and when no member answered. err is nil when the
// instance runs, also when the start returned an error and the instance runs
// after it. An error that Incus answered is marked with [plan.Final].
func StartInstance(ctx context.Context, a *plan.Action, c *model.Cluster, i Instance) (asked bool, err error) {
	srv, _, err := reach(ctx, a.Target, memberAddresses(c))
	if err != nil {
		return false, err
	}

	srv = srv.UseProject(i.Project)
	if runs(srv, i.Name) {
		return false, nil
	}

	err = changeState(ctx, srv, i.Name, api.InstanceStatePut{Action: "start"}, startDeadline)
	if err == nil || runs(srv, i.Name) {
		return true, nil
	}

	return true, fmt.Errorf("%s: %w", i.ref(), err)
}

// leftGone says that a start step leaves e's app alone, which Incus no longer has.
func leftGone(a *plan.Action, e StoppedApp) {
	a.Say(fmt.Sprintf("left alone: %s, it is gone", e.ref()))
}

// runs reports whether srv reads instance name as one that runs.
func runs(srv incus.InstanceServer, name string) bool {
	now, _, err := srv.GetInstance(name)

	return err == nil && IsRunning(now.Status)
}

// clearListStep removes the list of stopped apps kept when it runs, but for the entries whose app is in Error or that still count, read at c's members.
func clearListStep(c *model.Cluster) plan.Step {
	members := memberAddresses(c)

	return plan.Step{
		Name:  "clear the list of stopped apps",
		Again: true,
		Say:   "remove the kept list of stopped apps, so another power-on starts none of them, but keep the entry of each app that is in Error or still stopped as the power-off or a failed start left it",
		Do: func(ctx context.Context, a *plan.Action) error {
			kept, err := keptNow(ctx, a)
			if err != nil {
				return err
			}

			left, statuses, err := unstarted(ctx, a, members, kept.Stopped)

			switch {
			case err != nil:
				return err
			case len(left) == 0:
				return a.Keep(moduleName, nil)
			}

			err = a.Keep(moduleName, Kept{Stopped: left})
			if err != nil {
				return err
			}

			for n, e := range left {
				a.Say(keptLine(e, statuses[n]))
			}

			return nil
		},
	}
}

// keptLine says that e stays listed with its app in status, and for a stopped one how to start it.
func keptLine(e StoppedApp, status string) string {
	line := fmt.Sprintf("kept for the next power-on: %s, it is %s", e.ref(), status)
	if status == api.Stopped.String() {
		line += ". Resume this operation to start it"
	}

	return line
}

// unstarted are the entries of list whose instance is in Error, each with its last_used_at, and those that still count, with each one's status, read through members. It fails when one can't be read, but for an instance that is gone.
func unstarted(ctx context.Context, a *plan.Action, members []string, list []StoppedApp) ([]StoppedApp, []string, error) {
	read, err := readEach(ctx, a.Target, members, refsOf(list))
	if err != nil {
		return nil, nil, err
	}

	var (
		left     []StoppedApp
		statuses []string
		errs     []error
	)

	for _, e := range list {
		now := read[instanceRef{e.Project, e.Name}]

		switch {
		case api.StatusErrorCheck(now.err, http.StatusNotFound):
		case now.err != nil:
			errs = append(errs, fmt.Errorf("%s: %w", e.ref(), answered(nil, now.err)))
		case now.instance.inError():
			left = append(left, e.usedAt(now.instance.LastUsed))
			statuses = append(statuses, now.instance.Status)
		case e.counts(&now.instance):
			left = append(left, e)
			statuses = append(statuses, now.instance.Status)
		}
	}

	return left, statuses, errors.Join(errs...)
}

// refsOf are the instances of list's entries.
func refsOf(list []StoppedApp) []instanceRef {
	refs := make([]instanceRef, len(list))
	for n, e := range list {
		refs[n] = instanceRef{e.Project, e.Name}
	}

	return refs
}

// nothingLeftToStart holds when no entry of toStart still counts on c, each by the one c has kept where that isn't the one planned has, and when toStart is empty.
func nothingLeftToStart(p *plan.Plan, planned Kept, toStart []StoppedApp) model.Check {
	return func(c *model.Cluster) error {
		if len(toStart) == 0 {
			return nil
		}

		err := formedAndRead(c)
		if err != nil {
			return err
		}

		var errs []error
		for _, e := range counting(apps(p, c), entriesNow(planned, keptIn(c), toStart)) {
			errs = append(errs, fmt.Errorf("%s is still stopped", e.ref()))
		}

		return join(errs)
	}
}

// keptIn is what the module kept as c has it, empty when it kept nothing.
func keptIn(c *model.Cluster) Kept {
	kept := From(c).Kept
	if kept == nil {
		return Kept{}
	}

	return *kept
}

// keptNow is what the module keeps now, empty when it keeps nothing.
func keptNow(ctx context.Context, a *plan.Action) (Kept, error) {
	doc, err := a.Kept(ctx, moduleName)
	if err != nil {
		return Kept{}, err
	}

	kept, err := decodeKept(doc)
	if err != nil || kept == nil {
		return Kept{}, err
	}

	return *kept, nil
}

// entriesNow is list, each entry as now has it where that isn't what planned has, as after a failed start. An entry of the power-off that the plan had is no reason to leave an app alone, since --all-stopped starts the ones started since too.
func entriesNow(planned, now Kept, list []StoppedApp) []StoppedApp {
	entries := slices.Clone(list)

	for n, e := range list {
		kept := now.entry(e)
		if !kept.LastUsed.Equal(planned.entry(e).LastUsed) {
			entries[n] = kept
		}
	}

	return entries
}

// entry is the entry kept for e's app, e itself without one.
func (k Kept) entry(e StoppedApp) StoppedApp {
	n := slices.IndexFunc(k.Stopped, e.sameApp)
	if n < 0 {
		return e
	}

	return k.Stopped[n]
}

// with is k with each of entries in place of the one of its app, or at the end without one.
func (k Kept) with(entries []StoppedApp) Kept {
	k.Stopped = slices.Clone(k.Stopped)

	for _, e := range entries {
		n := slices.IndexFunc(k.Stopped, e.sameApp)
		if n < 0 {
			k.Stopped = append(k.Stopped, e)
		} else {
			k.Stopped[n] = e
		}
	}

	return k
}

// usedAt is e with t as its last_used_at, e as it is when t is empty.
func (e StoppedApp) usedAt(t time.Time) StoppedApp {
	if !t.IsZero() {
		e.LastUsed = t
	}

	return e
}

// sameApp reports whether other is an entry of e's app.
func (e StoppedApp) sameApp(other StoppedApp) bool {
	return e.Project == other.Project && e.Name == other.Name
}

// ref is the entry as <project>/<name>.
func (e StoppedApp) ref() string {
	return e.Project + "/" + e.Name
}
