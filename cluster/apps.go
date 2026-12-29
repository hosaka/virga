package cluster

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
)

// Infrastructure is a module that names instances that the cluster itself
// needs, such as the instance that the controller of LINSTOR runs in. The
// instances that the modules name are the infrastructure of the cluster, and
// every other instance is an app.
//
// The names decide what [PowerOff] and [PowerOn] do with an instance. A
// power-off stops the apps and not the infrastructure, so an instance of the
// infrastructure runs until its member goes off. A power-on waits until every
// instance of the infrastructure runs, and only then starts the apps. The
// linstor module of Virga, [hosaka.cc/virga/linstor], refuses a power-off while
// an instance of the infrastructure has a volume on LINSTOR.
type Infrastructure interface {
	// Infrastructure returns the instances that the cluster needs, as the
	// model c has them. Only the Project and the Name of each Instance
	// count.
	//
	// Virga calls it while it makes a plan, and again for each model that a
	// check of the plan judges. So take the answer from c and send no
	// request. Leave an instance out while your module doesn't know it.
	//
	// If the cluster has no instance of a name that Infrastructure returns,
	// the wait of a power-on for the infrastructure fails.
	Infrastructure(c *model.Cluster) []Instance
}

// apps are c's instances that no module of p names as infrastructure, by project and name.
func apps(p *plan.Plan, c *model.Cluster) []Instance {
	named := infrastructureNames(p, c)

	return slices.DeleteFunc(sortedInstances(c), func(i Instance) bool { return named[i.ref()] })
}

// InfrastructureOf returns the instances of the model c that a module names as
// infrastructure, sorted by project and name. It asks each module of the plan p
// that implements [Infrastructure], and it returns each instance as the part of
// the cluster module has it. c must have that part, as for [From].
func InfrastructureOf(p *plan.Plan, c *model.Cluster) []Instance {
	named := infrastructureNames(p, c)

	return slices.DeleteFunc(sortedInstances(c), func(i Instance) bool { return !named[i.ref()] })
}

// infrastructureNames are the instances the modules of p name as infrastructure of c, by ref.
func infrastructureNames(p *plan.Plan, c *model.Cluster) map[string]bool {
	named := map[string]bool{}

	for _, h := range plan.Hooks[Infrastructure](p) {
		for _, i := range h.Infrastructure(c) {
			named[i.ref()] = true
		}
	}

	return named
}

// sortedInstances are c's instances by project and name.
func sortedInstances(c *model.Cluster) []Instance {
	list := slices.Clone(From(c).Instances)

	slices.SortFunc(list, func(a, b Instance) int {
		return cmp.Or(strings.Compare(a.Project, b.Project), strings.Compare(a.Name, b.Name))
	})

	return list
}

// instanceOf is the instance of project and name among instances, nil when there is none.
func instanceOf(instances []Instance, project, name string) *Instance {
	i := slices.IndexFunc(instances, func(i Instance) bool { return i.Project == project && i.Name == name })
	if i < 0 {
		return nil
	}

	return &instances[i]
}

// gone reports whether Incus answers that it has no instance name.
func gone(srv incus.InstanceServer, name string) bool {
	_, _, err := srv.GetInstance(name)

	return api.StatusErrorCheck(err, http.StatusNotFound)
}

// ref is the instance as <project>/<name>.
func (i Instance) ref() string {
	return i.Project + "/" + i.Name
}

// IsRunning reports whether status is that of an instance that runs. status is
// the Status of an [Instance], and IsRunning reports true for "Running" and
// "Ready". Incus gives an instance the status Ready when its guest said that it
// is ready.
//
// IsRunning reports false for "Frozen". A frozen instance is paused, although
// Incus refuses to start it as it refuses to start one that runs.
func IsRunning(status string) bool {
	return status == api.Running.String() || status == api.Ready.String()
}

// stopped reports whether Incus says the instance is stopped.
func (i Instance) stopped() bool {
	return i.Status == api.Stopped.String()
}

// inError reports whether Incus lists the instance in Error, as it does while it can't reach its member.
func (i Instance) inError() bool {
	return i.Status == api.Error.String()
}

// instanceRead is what Incus answered to a read of one instance.
type instanceRead struct {
	instance Instance
	err      error
}

// readEach reads each of refs at once through the first of members that answers, all within RequestTimeout. It fails when no member answers.
func readEach(ctx context.Context, t *module.Target, members []string, refs []instanceRef) (map[instanceRef]instanceRead, error) {
	if len(refs) == 0 {
		return nil, nil
	}

	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	srv, _, err := reach(ctx, t, members)
	if err != nil {
		return nil, err
	}

	answers := make([]instanceRead, len(refs))

	var wg sync.WaitGroup
	for n, ref := range refs {
		wg.Go(func() {
			now, _, err := srv.UseProject(ref.project).GetInstance(ref.name)
			if err != nil {
				answers[n].err = err

				return
			}

			answers[n].instance = instanceFrom(*now)
		})
	}

	wg.Wait()

	reads := map[instanceRef]instanceRead{}
	for n, ref := range refs {
		reads[ref] = answers[n]
	}

	return reads, nil
}

// counts reports whether the entry still stands for an app a power-off or a failed start left stopped. i is the app of its project and name, nil when there is none, and the entry counts while i is Stopped and has its LastUsed, by time.Time.Equal, or any when the entry has none.
func (e StoppedApp) counts(i *Instance) bool {
	return i != nil && i.stopped() && (e.LastUsed.IsZero() || i.LastUsed.Equal(e.LastUsed))
}
