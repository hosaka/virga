// Package hooked is a test-only module that takes part in every hook and records the order it is called in.
package hooked

import (
	"context"
	"encoding/json"
	"slices"
	"sync"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
)

// Module is a module with an empty part and no checks that adds a gate, a step and a postcondition at each moment of every hook.
type Module struct {
	Label string                                                   // its name
	After []string                                                 // its Reads
	Log   *Log                                                     // nil: logs nothing.
	OnDo  func(ctx context.Context, moment string) error           // called by each of its steps. nil: nothing.
	Infra []cluster.Instance                                       // what it names as infrastructure
	Order func(c *model.Cluster) []plan.Before                     // what it says of the order among members. nil: nothing.
	Mode  func(c *model.Cluster, member string) (mode, why string) // what it says of how a member evacuates. nil: nothing.
	Needs []string                                                 // the members it needs rebooted in an update
}

var (
	_ module.Module          = Module{}
	_ module.Observer        = Module{}
	_ module.Checker         = Module{}
	_ cluster.Bootstrapper   = Module{}
	_ cluster.Joiner         = Module{}
	_ cluster.Remover        = Module{}
	_ cluster.PowerOffer     = Module{}
	_ cluster.PowerOner      = Module{}
	_ cluster.Infrastructure = Module{}
	_ incusos.Updater        = Module{}
	_ incusos.Orderer        = Module{}
	_ incusos.RebootRequirer = Module{}
	_ incusos.Rebooter       = Module{}
	_ incusos.Evacuator      = Module{}
)

// Name is its Label.
func (m Module) Name() string {
	return m.Label
}

// Reads is its After.
func (m Module) Reads() []string {
	return m.After
}

// Observe is an empty part.
func (Module) Observe(context.Context, *module.Target, *model.Cluster, json.RawMessage) (any, error) {
	return struct{}{}, nil
}

// DecodePart is an empty part, whatever was recorded.
func (Module) DecodePart([]byte) (any, error) {
	return struct{}{}, nil
}

// Checks are none.
func (Module) Checks() []model.NamedCheck {
	return nil
}

// ClusterFormed adds the moment formed.
func (m Module) ClusterFormed(p *plan.Plan, _ *model.Cluster, _ cluster.BootstrapArgs) {
	m.moment(p, "formed")
}

// BeforeJoin adds the moment before <node>.
func (m Module) BeforeJoin(p *plan.Plan, _ *model.Cluster, a cluster.JoinArgs) {
	m.moment(p, "before "+a.Node)
}

// AfterJoin adds the moment after <node>.
func (m Module) AfterJoin(p *plan.Plan, _ *model.Cluster, a cluster.JoinArgs) {
	m.moment(p, "after "+a.Node)
}

// RemoveMember adds the moment remove <member>.
func (m Module) RemoveMember(p *plan.Plan, _ *model.Cluster, a cluster.RemoveArgs) {
	m.moment(p, "remove "+a.Member)
}

// AppsRunning adds the moment apps running.
func (m Module) AppsRunning(p *plan.Plan, _ *model.Cluster, _ cluster.PowerOffArgs) {
	m.moment(p, "apps running")
}

// AppsStopped adds the moment apps stopped.
func (m Module) AppsStopped(p *plan.Plan, _ *model.Cluster, _ cluster.PowerOffArgs) {
	m.moment(p, "apps stopped")
}

// InfrastructureRunning adds the moment infrastructure running.
func (m Module) InfrastructureRunning(p *plan.Plan, _ *model.Cluster, _ cluster.PowerOnArgs) {
	m.moment(p, "infrastructure running")
}

// BeforeStaging adds the moment before staging.
func (m Module) BeforeStaging(p *plan.Plan, _ *model.Cluster, _ incusos.UpdateArgs) {
	m.moment(p, "before staging")
}

// BeforeCheck adds the moment before check <member>.
func (m Module) BeforeCheck(p *plan.Plan, _ *model.Cluster, _ incusos.UpdateArgs, member string) {
	m.moment(p, "before check "+member)
}

// BeforeFirstReboot adds the moment before first reboot.
func (m Module) BeforeFirstReboot(p *plan.Plan, _ *model.Cluster, _ incusos.UpdateArgs) {
	m.moment(p, "before first reboot")
}

// MemberOrder is what its Order says of c, nothing when it is nil.
func (m Module) MemberOrder(c *model.Cluster) ([]plan.Before, error) {
	if m.Order == nil {
		return nil, nil
	}

	return m.Order(c), nil
}

// NeedsReboot reports whether member is one of its Needs.
func (m Module) NeedsReboot(_ *model.Cluster, member, _ string) (needed bool, why error) {
	return slices.Contains(m.Needs, member), nil
}

// BeforeReboot adds the moment before reboot <member>.
func (m Module) BeforeReboot(p *plan.Plan, _ *model.Cluster, a incusos.RebootArgs) {
	m.moment(p, "before reboot "+a.Member)
}

// AfterReboot adds the moment after reboot <member>.
func (m Module) AfterReboot(p *plan.Plan, _ *model.Cluster, a incusos.RebootArgs) {
	m.moment(p, "after reboot "+a.Member)
}

// AfterRestore adds the moment after the restore of <member>.
func (m Module) AfterRestore(p *plan.Plan, _ *model.Cluster, a incusos.RebootArgs) {
	m.moment(p, "after the restore of "+a.Member)
}

// EvacuationMode is what its Mode says of c and member, nothing when it is nil.
func (m Module) EvacuationMode(c *model.Cluster, member string) (mode, why string) {
	if m.Mode == nil {
		return "", ""
	}

	return m.Mode(c, member)
}

// Infrastructure is its Infra.
func (m Module) Infrastructure(*model.Cluster) []cluster.Instance {
	return m.Infra
}

// moment adds a gate that logs and holds, a step without a Done that logs and calls OnDo, and a postcondition that holds, each "<label> <moment>".
func (m Module) moment(p *plan.Plan, moment string) {
	name := m.Label + " " + moment

	p.Gate(name, func(*model.Cluster) error {
		m.Log.add(m.Label + " gate " + moment)

		return nil
	})

	p.Step(plan.Step{
		Name: name,
		Say:  "do what module " + m.Label + " does at " + moment,
		Do: func(ctx context.Context, _ *plan.Action) error {
			m.Log.add(m.Label + " do " + moment)

			if m.OnDo == nil {
				return nil
			}

			return m.OnDo(ctx, moment)
		},
	})

	p.Post(name, func(*model.Cluster) error { return nil })
}

// Log is what the modules sharing it did, in order: "<label> gate <moment>", "<label> do <moment>".
type Log struct {
	mu    sync.Mutex
	lines []string
}

// Lines are the lines logged so far.
func (l *Log) Lines() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return slices.Clone(l.lines)
}

func (l *Log) add(line string) {
	if l == nil {
		return
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.lines = append(l.lines, line)
}
