package cluster

import (
	"cmp"
	"slices"
	"strings"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

// Infrastructure is a module that names the instances the cluster depends on.
type Infrastructure interface {
	// Infrastructure names the instances of c the cluster depends on, by project and name.
	Infrastructure(c *model.Cluster) []Instance
}

// apps are c's instances that no module of p names as infrastructure, by project and name.
func apps(p *plan.Plan, c *model.Cluster) []Instance {
	infrastructure := map[string]bool{}

	for _, h := range plan.Hooks[Infrastructure](p) {
		for _, i := range h.Infrastructure(c) {
			infrastructure[i.ref()] = true
		}
	}

	var list []Instance

	for _, i := range From(c).Instances {
		if !infrastructure[i.ref()] {
			list = append(list, i)
		}
	}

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

// ref is the instance as <project>/<name>.
func (i Instance) ref() string {
	return i.Project + "/" + i.Name
}

// stopped reports whether Incus says the instance is stopped.
func (i Instance) stopped() bool {
	return i.Status == api.Stopped.String()
}

// counts reports whether the entry still stands for an app a power-off stopped. i is the app of its project and name, nil when there is none, and the entry counts while i is Stopped and has its LastUsed, by time.Time.Equal.
func (e StoppedApp) counts(i *Instance) bool {
	return i != nil && i.stopped() && i.LastUsed.Equal(e.LastUsed)
}
