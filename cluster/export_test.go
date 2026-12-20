package cluster

import (
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

// Apps are c's instances that no module of p names as infrastructure, by project and name.
func Apps(p *plan.Plan, c *model.Cluster) []Instance {
	return apps(p, c)
}

// Counts reports whether the entry still stands for an app a power-off stopped, i its app or nil.
func (e StoppedApp) Counts(i *Instance) bool {
	return e.counts(i)
}
