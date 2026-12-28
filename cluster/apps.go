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

// Infrastructure is a module that names the instances the cluster depends on.
type Infrastructure interface {
	// Infrastructure names the instances of c the cluster depends on, by project and name. One that isn't in the cluster fails a power-on, and one with a volume on LINSTOR refuses a power-off.
	Infrastructure(c *model.Cluster) []Instance
}

// apps are c's instances that no module of p names as infrastructure, by project and name.
func apps(p *plan.Plan, c *model.Cluster) []Instance {
	named := infrastructureNames(p, c)

	return slices.DeleteFunc(sortedInstances(c), func(i Instance) bool { return named[i.ref()] })
}

// InfrastructureOf are c's instances that a module of p names as infrastructure, by project and name.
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

// IsRunning reports whether status is that of an instance that runs, which Incus gives as Ready once its guest has said that it is. A Frozen one is paused and doesn't, though Incus refuses to start it as it does one that runs.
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
