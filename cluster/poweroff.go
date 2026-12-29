package cluster

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"
	"github.com/lxc/incus/v7/shared/util"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
)

// offDeadline is how long a member has to go off once it is asked, and all of them at the end. Tests shorten it.
var offDeadline = 15 * time.Minute

// A stop reads an app every stopRead after a cut connection, and waits stopMargin beyond its shutdown timeout. Tests shorten both.
var (
	stopRead   = 2 * time.Second
	stopMargin = time.Minute
)

// PowerOffArgs are the arguments of [PowerOff], which is the command virga
// cluster poweroff. The operation takes no argument, so the type has no field.
type PowerOffArgs struct{}

// PowerOffer is a module that takes part in a power-off, which is the operation
// [PowerOff].
//
// Virga calls both hooks while it makes the plan, and c is the model that the
// plan is made from. It calls them in two cases that a hook must be ready for.
// In the first, no cluster answered, and the Server of c is nil. In the second,
// the operation is resumed after an earlier run began to power off a member,
// and [PowerOffBegan] reports true. Some members are off then and the apps are
// stopped, but c is still the model from the start of the operation.
type PowerOffer interface {
	// AppsRunning adds to the plan p what the module does while every app
	// still runs. Its entries come before the step that keeps the list of
	// the running apps and before the steps that stop the apps.
	AppsRunning(p *plan.Plan, c *model.Cluster, a PowerOffArgs)

	// AppsStopped adds to the plan p what the module does when the apps are
	// stopped, before the first member is powered off.
	AppsStopped(p *plan.Plan, c *model.Cluster, a PowerOffArgs)
}

// PowerOff is the operation behind virga cluster poweroff. It stops the apps
// and powers off every member through the IncusOS API of the member. An app is
// an instance that no module names with [Infrastructure], and PowerOff doesn't
// stop the instances that a module names.
//
// Its plan has these parts, in this order:
//
//   - Virga calls [PowerOffer.AppsRunning] of each module.
//   - A step keeps the list of the apps that run, in a [Kept], for the next
//     power-on.
//   - The apps stop, those with the highest boot.stop.priority first.
//   - Virga calls [PowerOffer.AppsStopped] of each module.
//   - The members are powered off one after the other, the database leader
//     last. Virga waits until nothing answers at the address of any member.
//
// PowerOff.With(PowerOffArgs{}) returns the intent to run the operation, for a
// test. [Module.PowerOff] returns the same intent.
var PowerOff = op.New(powerOffSpec)

// powerOffSpec is what declares PowerOff: its help and its plan.
var powerOffSpec = op.Spec[PowerOffArgs]{
	Name:    "poweroff",
	Summary: "Stop the apps and power off every member",
	Description: `Stop the apps and power off every member, for maintenance. To start again, power the
machines on and run virga cluster poweron. For an environment, virga env start does
both.

An app is an instance that the cluster itself doesn't need. Other instances are part of
the cluster, such as the controller of LINSTOR or the databases of OVN. Virga calls
these infrastructure. It doesn't stop them, so they go down with their member.

Virga first saves a list of the apps that run, for virga cluster poweron. Then it stops
the apps, those with the highest boot.stop.priority first. Each app has the time in its
boot.host_shutdown_timeout to stop cleanly. After that Virga stops it by force.

Then Virga powers off one member after the other through its IncusOS API. The database
leader is the last one.`,
	Examples: []string{"virga cluster poweroff", "virga cluster poweroff --dry-run"},
	Plan:     planPowerOff,
	TakesPart: func(m module.Module) bool {
		_, powersOff := m.(PowerOffer)
		_, names := m.(Infrastructure)

		return powersOff || names
	},
}

// planPowerOff notes the running apps, stops them by priority and powers off every member, the database leader last.
func planPowerOff(p *plan.Plan, c *model.Cluster, a PowerOffArgs) {
	members := powerOffOrder(c)
	began := PowerOffBegan(p, c)
	asked := asks{p: p, sent: map[string]bool{}}

	p.Gate("a cluster to power off", clusterToPowerOff(began))
	p.Gate("every member is online", onlineOrPoweredOff(p, members, began))
	p.Gate("every member answers at its address", answeringOrPoweredOff(p, members, began))
	p.Gate("the cluster's instances were read", instancesRead)

	for _, member := range slices.Sorted(maps.Keys(c.Members)) {
		next, ok := incusos.BootsAnother(c, member)
		if ok {
			p.Note(fmt.Sprintf("%s runs %s and boots %s at its next power-on", member, incusos.From(c).Nodes[member].Release, next))
		}
	}

	stopping, unread := running(apps(p, c)), formedAndRead(c)

	switch {
	case began:
		p.Summary("powers off " + strings.Join(members, ", "))
	case unread != nil:
		p.Summary("stops the apps, which weren't read, then powers off " + strings.Join(members, ", "))
	case len(stopping) == 0:
		p.Summary("no app runs, powers off " + strings.Join(members, ", "))
	default:
		p.Summary(fmt.Sprintf("stops %s, then powers off %s", numbered(len(stopping), "1 app", "%d apps"), strings.Join(members, ", ")))
	}

	p.Section("stop the apps")

	hooks := plan.Hooks[PowerOffer](p)
	for _, h := range hooks {
		h.AppsRunning(p, c, a)
	}

	// Without a cluster no app can be told, and the list an earlier power-off kept stays.
	if c.Server != nil {
		notesStops(p, c, stopping, began)

		for _, i := range InfrastructureOf(p, c) {
			if util.IsFalse(i.Autostart) {
				p.Note(fmt.Sprintf("%s has boot.autostart=%s, so it won't start with its member. The power-on waits until someone starts it with incus start", i.ref(), i.Autostart))
			}
		}

		// Unread instances refuse a plan's own run at its gate, and a carried run keeps the older list.
		if instancesRead(c) == nil {
			p.Step(noteStep(p, c))
		}
	}

	// Every stop comes before the first power-off, so once one began they all ran.
	if !began {
		groups := byStopPriority(stopping)
		for _, priority := range slices.Backward(slices.Sorted(maps.Keys(groups))) {
			p.Step(stopStep(c, priority, groups[priority]))
		}
	}

	p.Section("power off the members")

	for _, h := range hooks {
		h.AppsStopped(p, c, a)
	}

	var silent []model.Check

	for _, member := range members {
		p.Step(powerOffStep(c, member, asked))
		silent = append(silent, asked.silent(member))
	}

	p.Wait(plan.Wait{Name: "nothing answers at any member's address", Probe: asked.allOffNow(c, members), Deadline: offDeadline})

	// A command or a person that carries the power-off out asks the members itself.
	p.Post("no member answers", every(silent...))
}

// notesStops notes on p the apps of c that it stops, none once a member's power-off began, and the infrastructure it leaves running, or that no module names any.
func notesStops(p *plan.Plan, c *model.Cluster, stopping []Instance, began bool) {
	switch {
	case began:
		p.Note("the apps were stopped before the first member went off. One started since goes down with its member, and Incus starts it again with it unless its boot.autostart says otherwise")
	case instancesRead(c) != nil:
		p.Note(fmt.Sprintf("which apps it stops isn't known, %v", instancesRead(c)))
	case len(stopping) == 0:
		p.Note("no app runs, so it stops none")
	default:
		p.Note("the apps it stops", refStrings(stopping)...)
	}

	named := InfrastructureOf(p, c)
	left := running(named)

	switch {
	case len(named) == 0:
		p.Note("no module names any infrastructure")
	case len(left) == 0:
		p.Note("no infrastructure runs, so it leaves none running")
	default:
		p.Note("the infrastructure it leaves running", refStrings(left)...)
	}
}

// refStrings are the instances by project and name.
func refStrings(instances []Instance) []string {
	refs := make([]string, len(instances))
	for n, i := range instances {
		refs[n] = i.ref()
	}

	return refs
}

// asks are the members a power-off asked to go off: those this run's request went out to, and those whose power-off an earlier run of p's operation began.
type asks struct {
	p    *plan.Plan
	sent map[string]bool
}

// off holds when member was asked and is silent.
func (a asks) off(member string) model.Check {
	return func(c *model.Cluster) error {
		err := a.wasAsked(member)
		if err != nil {
			return err
		}

		return a.silent(member)(c)
	}
}

// silent holds when nothing answers at member's address. A name that no longer resolves counts as silence only when this run asked member, as when the power-off took the name server down.
func (a asks) silent(member string) model.Check {
	return func(c *model.Cluster) error {
		return offIn(c, member, a.sent[member])
	}
}

// offNow asks what off does with one dial of member's address in c, and dials nothing for one that wasn't asked or has no address.
func (a asks) offNow(c *model.Cluster, member string) plan.Probe {
	return func(ctx context.Context, _ *plan.Action) error {
		err := a.wasAsked(member)
		if err != nil {
			return err
		}

		address := c.Nodes[member].Address
		if address == "" {
			return fmt.Errorf("%s isn't in the model", member)
		}

		return offNode(member, address, probeNode(ctx, address), a.sent[member])
	}
}

// allOffNow asks offNow of all of members at once, and is their failures on one line.
func (a asks) allOffNow(c *model.Cluster, members []string) plan.Probe {
	return func(ctx context.Context, action *plan.Action) error {
		errs := make([]error, len(members))

		var wg sync.WaitGroup
		for n, member := range members {
			wg.Go(func() { errs[n] = a.offNow(c, member)(ctx, action) })
		}

		wg.Wait()

		return join(errs)
	}
}

// wasAsked fails when neither this run nor an earlier one asked member to go off.
func (a asks) wasAsked(member string) error {
	if !a.sent[member] && !a.p.Began(powerOffName(member)) {
		return fmt.Errorf("%s hasn't been asked to power off", member)
	}

	return nil
}

// PowerOffBegan reports whether an earlier run of the operation began to power
// off a member. p is the plan of a power-off, and c is the model that the plan
// is made from. It reports false on the first run of the operation.
//
// A hook of [PowerOffer] calls it to find out whether the power-off is resumed
// at a point where the apps are stopped and some members are off.
func PowerOffBegan(p *plan.Plan, c *model.Cluster) bool {
	return slices.ContainsFunc(powerOffOrder(c), func(m string) bool { return p.Began(powerOffName(m)) })
}

// clusterToPowerOff holds when the cluster is formed and its members were read, or when began says that an earlier run began the power-off of one.
func clusterToPowerOff(began bool) model.Check {
	return func(c *model.Cluster) error {
		err := formed(c)

		switch {
		// Once members go off, the last ones lose the quorum, and give no list of the members while they still answer.
		case err == nil, began:
			return nil
		case errors.Is(err, model.ErrMembersUnread):
			return err
		}

		for _, n := range From(c).Nodes {
			if n.Answers {
				return fmt.Errorf("%w. If the nodes form no cluster, stop them with virga env stop", err)
			}
		}

		return errors.New("nothing answers at any node's address, so Virga can't tell whether a cluster runs")
	}
}

// onlineOrPoweredOff holds when each of members, the plan's, is Online or an earlier run of p's operation began its power-off. Once that began one, as began says, the others can have lost the quorum, so it passes a list that wasn't read and leaves them to answeringOrPoweredOff.
func onlineOrPoweredOff(p *plan.Plan, members []string, began bool) model.Check {
	return func(c *model.Cluster) error {
		err := formed(c)
		if err != nil && began {
			return nil
		}

		if err != nil {
			return err
		}

		var errs []error

		for _, name := range members {
			m, ok := c.Members[name]

			switch {
			case p.Began(powerOffName(name)):
			case !ok:
				errs = append(errs, fmt.Errorf("%s isn't a member", name))
			default:
				errs = append(errs, online(name, m))
			}
		}

		return join(errs)
	}
}

// answeringOrPoweredOff holds when the Incus of each of members whose power-off no earlier run of p's operation began answers at its address. It says what a silent one answered to its power-off, when an earlier run got an error, and once a power-off began, as began says, how to go on.
func answeringOrPoweredOff(p *plan.Plan, members []string, began bool) model.Check {
	return func(c *model.Cluster) error {
		var errs []error

		for _, member := range members {
			if !p.Began(powerOffName(member)) {
				errs = append(errs, answersOrRefused(p, c, member, began))
			}
		}

		return join(errs)
	}
}

// answersOrRefused is incusAnswers of member. For one that is silent after it refused its power-off in an earlier run, it is what it answered and how to go on. Once a power-off began, one whose address answers and whose Incus gives none also gets how to go on.
func answersOrRefused(p *plan.Plan, c *model.Cluster, member string, began bool) error {
	n, ok := From(c).Nodes[member]
	answer := p.Answered(powerOffName(member))

	// Whether a member is off can't be told when its name doesn't resolve.
	if ok && !n.Answers && n.Unresolved == "" && answer != "" {
		return fmt.Errorf("%s answered %s to its power-off and doesn't answer now. Switch it on and resume the operation, or abandon it", member, answer)
	}

	err := incusAnswers(c, member)
	// Only an Incus that runs can be one that waits for the others.
	if began && n.Answers && n.Unresolved == "" && n.Unread != "" {
		return fmt.Errorf("%w. An Incus that starts while the others are off waits for them. Switch the others on and resume the operation, or abandon it and power %s off by hand", err, member)
	}

	return err
}

// instancesRead holds when the cluster's instances were read, or its server wasn't, which other gates judge.
func instancesRead(c *model.Cluster) error {
	s := From(c)
	if c.Server == nil || s.Unread == "" {
		return nil
	}

	return fmt.Errorf("the cluster's instances weren't read: %s", s.Unread)
}

// noteStep keeps the list of c's apps that run, with the entries of the list c's part has that still count, after it read each app in Error again, and c's infrastructure beside it.
func noteStep(p *plan.Plan, c *model.Cluster) plan.Step {
	var left []KeptInstance
	for _, i := range InfrastructureOf(p, c) {
		left = append(left, KeptInstance{Project: i.Project, Name: i.Name})
	}

	return plan.Step{
		Name:  "note the running apps",
		Keeps: true,
		Say:   "keep the list of the apps that run, with those an earlier power-off stopped that no one started since, for virga cluster poweron to start",
		Do: func(ctx context.Context, a *plan.Action) error {
			// An app that can't be read stays in Error, and noted names it.
			all, _ := ReadInError(ctx, a.Target, c, apps(p, c))

			// An interrupted read leaves an app in Error that may well run.
			if ctx.Err() != nil {
				return ctx.Err()
			}

			list, said := noted(all, From(c).Kept)

			err := a.Keep(moduleName, Kept{Stopped: list, Infrastructure: left, ByPowerOff: true})
			if err != nil {
				return err
			}

			a.Say(said)

			return nil
		},
	}
}

// ReadInError returns all, with each instance that has the status Error read
// again. Incus lists an instance with the status Error while the member that
// answers the list can't reach the member of the instance. Incus passes the
// read of one instance on to the member of that instance, so a second read can
// give the status that the instance has.
//
// ReadInError reads those instances through the first member that answers among
// the members of c with the status Online. It reads them all at the same time,
// within [module.RequestTimeout]. In the result:
//
//   - An instance that was read has what Incus says now, without its Pools,
//     FixedBy and Networks.
//   - An instance that Incus no longer has is left out.
//   - An instance that couldn't be read is as it was, and the error has its
//     name and the reason.
//   - Every other instance of all is as it was.
//
// If no member answers, the result is all as it was, and the error names each
// instance in Error. t is the target to reach the cluster through.
func ReadInError(ctx context.Context, t *module.Target, c *model.Cluster, all []Instance) ([]Instance, error) {
	var (
		refs  []instanceRef
		names []string
	)

	for _, i := range all {
		if i.inError() {
			refs = append(refs, instanceRef{i.Project, i.Name})
			names = append(names, i.ref())
		}
	}

	read, err := readEach(ctx, t, onlineMembers(c), refs)
	if err != nil {
		return all, fmt.Errorf("%s: %w", strings.Join(names, ", "), err)
	}

	var (
		left   []Instance
		unread []error
	)

	for _, i := range all {
		now := read[instanceRef{i.Project, i.Name}]

		switch {
		case !i.inError():
			left = append(left, i)
		case api.StatusErrorCheck(now.err, http.StatusNotFound):
		case now.err != nil:
			left = append(left, i)
			unread = append(unread, fmt.Errorf("%s: %w", i.ref(), now.err))
		default:
			left = append(left, now.instance)
		}
	}

	return left, errors.Join(unread...)
}

// noted is the list a power-off keeps, by project and name: the apps of all that run, and the entries of the earlier list that still count or whose app is in Error, each that counts with its app's boot.autostart.priority. It also says how many of each, how many of that list it dropped and which apps in Error may have run unlisted.
func noted(all []Instance, kept *Kept) ([]StoppedApp, string) {
	list := []StoppedApp{}

	for _, i := range running(all) {
		if !i.inError() {
			list = append(list, StoppedApp{Project: i.Project, Name: i.Name, LastUsed: i.LastUsed, AutostartPriority: i.AutostartPriority})
		}
	}

	runs := len(list)

	var earlier []StoppedApp
	if kept != nil {
		earlier = kept.Stopped
	}

	dropped := 0

	for _, e := range earlier {
		i := instanceOf(all, e.Project, e.Name)

		switch {
		case e.counts(i):
			e.AutostartPriority = i.AutostartPriority
			list = append(list, e)
		case i != nil && i.inError():
			list = append(list, e)
		case i != nil && !i.stopped():
			// The app runs, and the list has it as such.
		default:
			dropped++
		}
	}

	slices.SortFunc(list, func(a, b StoppedApp) int {
		return cmp.Or(strings.Compare(a.Project, b.Project), strings.Compare(a.Name, b.Name))
	})

	said := fmt.Sprintf("apps running: %d, kept from an earlier power-off's list: %d, dropped from that list as started since or gone: %d", runs, len(list)-runs, dropped)

	var unknown []string

	for _, i := range all {
		if i.inError() && !listedAsRead(list, i) {
			unknown = append(unknown, i.ref())
		}
	}

	if len(unknown) > 0 {
		said += ", not known whether they run: " + strings.Join(unknown, ", ")
	}

	return list, said
}

// listedAsRead reports whether list has an entry of i with the LastUsed i was read with, so i hasn't run since that entry.
func listedAsRead(list []StoppedApp, i Instance) bool {
	return !i.LastUsed.IsZero() && slices.ContainsFunc(list, func(e StoppedApp) bool {
		return e.Project == i.Project && e.Name == i.Name && e.LastUsed.Equal(i.LastUsed)
	})
}

// running are the apps whose status isn't Stopped.
func running(apps []Instance) []Instance {
	return slices.DeleteFunc(slices.Clone(apps), Instance.stopped)
}

// byStopPriority are apps by their boot.stop.priority, 0 when it isn't a number.
func byStopPriority(apps []Instance) map[int][]Instance {
	groups := map[int][]Instance{}

	for _, i := range apps {
		priority := number(i.StopPriority, 0)
		groups[priority] = append(groups[priority], i)
	}

	return groups
}

// stopStep stops the apps of group, all at once, reached at c's online members. Its deadline is the group's longest shutdown timeout and a minute.
func stopStep(c *model.Cluster, priority int, group []Instance) plan.Step {
	longest := 0
	names := make([]string, len(group))

	for n, i := range group {
		longest = max(longest, i.shutdownTimeout())
		names[n] = i.ref()
	}

	deadline := time.Duration(longest)*time.Second + stopMargin
	members := onlineMembers(c)

	var broken sync.Map // the ref of each app this run's Do left in Error

	return plan.Step{
		Name: fmt.Sprintf("stop the apps of priority %d", priority),
		Say:  fmt.Sprintf("stop %s at once with PUT /1.0/instances/<name>/state, each cleanly within its boot.host_shutdown_timeout, then by force", strings.Join(names, ", ")),
		Do: func(ctx context.Context, a *plan.Action) error {
			srv, _, err := reach(ctx, a.Target, members)
			if err != nil {
				return err
			}

			errs := make([]error, len(group))

			var wg sync.WaitGroup
			for n, i := range group {
				wg.Go(func() { errs[n] = stopApp(ctx, a, srv.UseProject(i.Project), i, deadline, &broken) })
			}

			wg.Wait()

			return errors.Join(errs...)
		},
		Done:     appsStopped(group, &broken),
		Deadline: deadline,
	}
}

// appsStopped holds when the cluster's instances were read and every one of group is Stopped, gone, or in Error and in broken.
func appsStopped(group []Instance, broken *sync.Map) model.Check {
	return func(c *model.Cluster) error {
		if c.Server == nil {
			return errors.New("the cluster wasn't read, so Virga can't tell whether the apps are stopped")
		}

		err := instancesRead(c)
		if err != nil {
			return err
		}

		var errs []error

		for _, i := range group {
			_, left := broken.Load(i.ref())

			now := instanceOf(From(c).Instances, i.Project, i.Name)
			if now != nil && !now.stopped() && (!left || !now.inError()) {
				errs = append(errs, fmt.Errorf("%s is %s", i.ref(), now.Status))
			}
		}

		return join(errs)
	}
}

// stopApp stops i unless it is stopped or gone: cleanly within the shutdown timeout it has now, then by force. Each waits within deadline, or longer for a longer timeout. A clean stop that got no answer is read until its deadline first. One in Error whose forced stop Incus answered with an error is added to broken.
func stopApp(ctx context.Context, a *plan.Action, srv incus.InstanceServer, i Instance, deadline time.Duration, broken *sync.Map) error {
	now, _, err := srv.GetInstance(i.Name)

	switch {
	case api.StatusErrorCheck(err, http.StatusNotFound):
		passedOver(a, i)

		return nil
	case err != nil:
		return fmt.Errorf("%s: %w", i.ref(), answered(nil, err))
	case now.Status == api.Stopped.String():
		return nil
	}

	timeout := instanceFrom(*now).shutdownTimeout()
	deadline = max(deadline, time.Duration(timeout)*time.Second+stopMargin)
	put := api.InstanceStatePut{Action: "stop", Timeout: timeout}

	end := time.Now().Add(deadline)

	err = changeState(ctx, srv, i.Name, put, deadline)
	if err == nil || ctx.Err() != nil {
		return err
	}

	// An error that isn't final got no answer, so the clean stop may still be under way.
	if !plan.IsFinal(err) {
		if time.Until(end) > 0 {
			a.Say(fmt.Sprintf("the connection broke while %s was stopping, reading on until it is stopped", i.ref()))
		}

		if stoppedBy(ctx, srv, i.Name, end) {
			return nil
		}
	}

	// An interrupted read leaves an app that may well be stopping.
	if ctx.Err() != nil {
		return ctx.Err()
	}

	if gone(srv, i.Name) {
		passedOver(a, i)

		return nil
	}

	a.Say(fmt.Sprintf("%s didn't stop cleanly, stopping it by force: %v", i.ref(), err))

	put.Force = true

	err = changeState(ctx, srv, i.Name, put, deadline)
	if err == nil {
		return nil
	}

	// A GET of one instance is answered by its own member, so Error there is the app's state and not a member out of reach.
	after, _, readErr := srv.GetInstance(i.Name)

	switch {
	case api.StatusErrorCheck(readErr, http.StatusNotFound):
		passedOver(a, i)
	case plan.IsFinal(err) && readErr == nil && after.Status == api.Error.String():
		broken.Store(i.ref(), true)
		a.Say(i.ref() + " is in Error and can't be stopped, left as it is")
	default:
		return fmt.Errorf("%s: %w", i.ref(), err)
	}

	return nil
}

// stoppedBy reads instance name every stopRead until end, and reports whether it was read as Stopped. It gives up on one that is gone.
func stoppedBy(ctx context.Context, srv incus.InstanceServer, name string, end time.Time) bool {
	for {
		now, _, err := srv.GetInstance(name)

		switch {
		case api.StatusErrorCheck(err, http.StatusNotFound):
			return false
		case err == nil && now.Status == api.Stopped.String():
			return true
		case time.Until(end) <= 0:
			return false
		}

		select {
		case <-ctx.Done():
			return false
		case <-time.After(min(stopRead, time.Until(end))):
		}
	}
}

// passedOver says that a stop step passes over i, which Incus no longer has.
func passedOver(a *plan.Action, i Instance) {
	a.Say(fmt.Sprintf("passed over %s, Incus no longer has it", i.ref()))
}

// changeState sends the state change put to instance name and waits for its operation within deadline.
func changeState(ctx context.Context, srv incus.InstanceServer, name string, put api.InstanceStatePut, deadline time.Duration) error {
	_, err := sendState(ctx, srv, name, put, deadline)

	return err
}

// sendState is changeState with the change's operation, nil when its request failed.
func sendState(ctx context.Context, srv incus.InstanceServer, name string, put api.InstanceStatePut, deadline time.Duration) (incus.Operation, error) {
	o, err := srv.UpdateInstanceState(name, put, "")
	if err != nil {
		return nil, answered(nil, err)
	}

	return o, wait(ctx, o, deadline)
}

// shutdownTimeout is i's boot.host_shutdown_timeout in seconds, 30 when it has none or one that isn't a number.
func (i Instance) shutdownTimeout() int {
	return number(i.HostShutdownTimeout, 30)
}

// number is value as an integer, fallback when it isn't one.
func number(value string, fallback int) int {
	n, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}

	return n
}

// powerOffOrder are c's members by name, the one whose roles have database-leader last.
func powerOffOrder(c *model.Cluster) []string {
	var order, leaders []string

	for _, name := range slices.Sorted(maps.Keys(c.Members)) {
		if slices.Contains(c.Members[name].Roles, "database-leader") {
			leaders = append(leaders, name)
		} else {
			order = append(order, name)
		}
	}

	return append(order, leaders...)
}

// powerOffStep powers member off through its IncusOS API and adds it to asked, done once it is off.
func powerOffStep(c *model.Cluster, member string, asked asks) plan.Step {
	return plan.Step{
		Name: powerOffName(member),
		Say:  fmt.Sprintf("power %s off with POST /1.0/system/:poweroff on its IncusOS API, done once nothing answers at %s", member, c.Nodes[member].Address),
		Do: func(ctx context.Context, a *plan.Action) error {
			err := incusos.PowerOff(ctx, a, c, member)
			answer := incusos.ErrorAnswer(err)

			switch {
			case answer != "":
				return plan.Refused(err, answer)
			case err != nil && !incusos.AnswerLost(err):
				return plan.Unsent(notAsked(member, err))
			}

			asked.sent[member] = true

			return err
		},
		Done:     asked.off(member),
		Probe:    asked.offNow(c, member),
		Deadline: offDeadline,
	}
}

// notAsked is why member wasn't asked, err of its request. For a failed lookup it also says that nothing tells whether member is off.
func notAsked(member string, err error) error {
	name, ok := module.Unresolved(err)
	if !ok {
		return err
	}

	return fmt.Errorf("%w: %w", untold(member, name), err)
}

// powerOffName is the name of the step that powers member off.
func powerOffName(member string) string {
	return "power off " + member
}
