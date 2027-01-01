// Package intake builds a topology from the model of a running cluster and writes it as a file, for virga init --cluster.
package intake

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/ovn"
	"hosaka.cc/virga/topology"
)

// The names of the modules, which are also the keys of their sections.
const (
	incusosModule = "incusos"
	clusterModule = "cluster"
	linstorModule = "linstor"
	ovnModule     = "ovn"
)

// satellite is the application that the linstor module adds to the seeds of a node when the topology has its section.
const satellite = "incus-linstor"

// incusPort is the port that an address in a topology has when it names none.
const incusPort = "8443"

// ErrRefused wraps every reason for which the topology can't describe the cluster.
var ErrRefused = errors.New("the topology can't describe this cluster")

// Result is what Build made of one cluster.
type Result struct {
	Topology *topology.Topology // as Parse reads its file back, so with the defaults
	Modules  []string           // the modules that main.go loads beside incusos and cluster: "linstor", "ovn"
	Report   Report
}

// Report has the parts of the command's output.
type Report struct {
	Nodes           int
	LeftOut         map[string][]string      // the paths of the secret fields that were left out, by node
	Pools           []string                 // the pools of the sections, for the lines on created_by
	LeftOutPools    []cluster.LeftOutPool    // the pools that the cluster section lacks, also the one of a linstor section
	LeftOutNetworks []cluster.LeftOutNetwork // the physical networks that the cluster section lacks
	LINSTOR         []string                 // linstor's notes
	Quotas          []string                 // the quota of each volume of a pool whose quotas differ
	Release         string                   // the one line on the release
	Outside         map[string][]string      // the paths of what hardware has no place for, by node
}

// Build makes the topology named name from c, a model with the parts of incusos, cluster, linstor and ovn, and from what hardware reads of each node without the applications in skip. Its error wraps ErrRefused unless something wasn't read.
func Build(ctx context.Context, name string, c *model.Cluster, hardware func(ctx context.Context, node string, skip []string) (incusos.Hardware, error)) (Result, error) {
	members, err := c.MemberNames()
	if err != nil {
		return Result{}, err
	}

	reasons := notOnline(c, members)

	storage, err := read(c, members)

	switch {
	case err != nil && len(reasons) > 0:
		// A member that isn't Online explains why a part of the cluster wasn't read.
		return Result{}, refused(reasons...)
	case err != nil:
		return Result{}, err
	}

	local := cluster.Import(c, storage.Pools)

	r := Result{
		Topology: &topology.Topology{Name: name, Modules: sections(local, storage)},
		Modules:  modules(c, storage),
		Report:   report(c, members, local, storage),
	}

	for _, node := range members {
		r.Topology.Nodes = append(r.Topology.Nodes, topology.Node{
			Name:    node,
			Address: withoutIncusPort(c.Members[node].Address),
			Drives:  slices.Concat(local.Drives[node], storage.Drives[node]),
		})
	}

	reasons = slices.Concat(reasons, local.Refusals, storage.Refusals, r.failures(local.Pools, sameNames(members, local.Drives, storage.Drives)))
	if len(reasons) > 0 {
		return Result{}, refused(reasons...)
	}

	var skip []string
	if storage.Section != nil {
		skip = []string{satellite}
	}

	for i, node := range members {
		h, err := hardware(ctx, node, skip)
		if err != nil {
			return Result{}, err
		}

		r.add(i, h)
	}

	r.Topology, err = r.readBack()
	if err != nil {
		return Result{}, refused(err)
	}

	return r, nil
}

func refused(reasons ...error) error {
	return fmt.Errorf("%w:\n%w", ErrRefused, errors.Join(reasons...))
}

func notOnline(c *model.Cluster, members []string) []error {
	var reasons []error

	for _, member := range members {
		status := c.Members[member].Status
		if status != model.Online {
			reasons = append(reasons, fmt.Errorf("%s is %s, and every member must be Online. Run this command again when %s is Online", member, status, member))
		}
	}

	return reasons
}

// read is what linstor reads from c, or what c lacks because a read failed.
func read(c *model.Cluster, members []string) (linstor.Imported, error) {
	err := unread(c, members)
	if err != nil {
		return linstor.Imported{}, err
	}

	storage := linstor.Import(c)

	return storage, storage.Unread
}

// unread is what c lacks of incusos and cluster because a read failed, nil when it lacks nothing that the topology or the report needs.
func unread(c *model.Cluster, members []string) error {
	var errs []error

	for _, member := range members {
		n, there := incusos.From(c).Nodes[member]

		switch {
		case !there:
			errs = append(errs, fmt.Errorf("the model has nothing on IncusOS on %s", member))
		case n.Unread != "":
			errs = append(errs, fmt.Errorf("IncusOS on %s couldn't be read: %s", member, n.Unread))
		}
	}

	s := cluster.From(c)
	if s.PoolsUnread != "" {
		// The networks are read after the pools, and have the same reason then.
		return errors.Join(append(errs, fmt.Errorf("the storage pools of the cluster couldn't be read: %s", s.PoolsUnread))...)
	}

	for _, pool := range slices.Sorted(maps.Keys(s.Pools)) {
		for _, member := range members {
			why := s.Pools[pool][member].Unread
			if why != "" {
				errs = append(errs, fmt.Errorf("pool %s couldn't be read on %s: %s", pool, member, why))
			}
		}
	}

	if s.NetworksUnread != "" {
		errs = append(errs, fmt.Errorf("the networks of the cluster couldn't be read: %s", s.NetworksUnread))
	}

	return errors.Join(errs...)
}

// sameNames refuses two drives of one node that both sections give one name. One drive in both sections is for the check of the linstor section to refuse.
func sameNames(members []string, local, storage map[string][]topology.Drive) []error {
	var reasons []error

	for _, node := range members {
		for _, d := range storage[node] {
			if slices.ContainsFunc(local[node], func(other topology.Drive) bool { return other.Name == d.Name && other.ID != d.ID }) {
				reasons = append(reasons, fmt.Errorf("%s has a drive of the cluster section and a drive of the linstor section that would both have the name %s. A drive is named after the letters and digits of its IncusOS pool, so give one of the pools another name", node, d.Name))
			}
		}
	}

	return reasons
}

// sections are the sections of the modules, without the one of a module that has nothing to say.
func sections(local cluster.Imported, storage linstor.Imported) map[string]any {
	sections := map[string]any{}

	if len(local.Pools) > 0 || len(local.Networks) > 0 {
		sections[clusterModule] = local.Settings
	}

	if storage.Section != nil {
		sections[linstorModule] = *storage.Section
	}

	return sections
}

// modules are those that main.go loads beside incusos and cluster.
func modules(c *model.Cluster, storage linstor.Imported) []string {
	var names []string

	if storage.Present {
		names = append(names, linstorModule)
	}

	if ovn.From(c).Connection != "" {
		names = append(names, ovnModule)
	}

	return names
}

// report is the report without what the nodes' hardware adds to it.
func report(c *model.Cluster, members []string, local cluster.Imported, storage linstor.Imported) Report {
	r := Report{
		Nodes:           len(members),
		LeftOut:         map[string][]string{},
		LeftOutPools:    local.LeftOut,
		LeftOutNetworks: local.LeftOutNetworks,
		LINSTOR:         storage.Notes,
		Quotas:          local.Quotas,
		Release:         releaseLine(c, members),
		Outside:         map[string][]string{},
	}

	for _, p := range local.Pools {
		r.Pools = append(r.Pools, p.Name)
	}

	if storage.Section != nil {
		r.Pools = append(r.Pools, storage.Section.Pool)
	}

	return r
}

// releaseLine says what the members run, and what the empty release of the topology means.
func releaseLine(c *model.Cluster, members []string) string {
	on := map[string][]string{} // the members by release

	for _, member := range members {
		release := incusos.From(c).Nodes[member].Release
		on[release] = append(on[release], member)
	}

	releases := slices.Sorted(maps.Keys(on))
	if len(releases) > 1 {
		for i, release := range releases {
			releases[i] = release + " on " + cluster.Enumerated(on[release])
		}
	}

	return "the members run IncusOS " + strings.Join(releases, ", ") + ". release in the topology is empty, so a copy installs the newest release. Set it to pin a copy to one release"
}

// withoutIncusPort is address as a topology has it, which leaves Incus's own port out.
func withoutIncusPort(address string) string {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != incusPort {
		return address
	}

	return host
}

// add gives the node at i its hardware, and the report what h lacks of it. The first node gives the topology its domain and time zone.
func (r *Result) add(i int, h incusos.Hardware) {
	node := &r.Topology.Nodes[i]
	node.Hardware = h.Seeds

	network := h.Seeds.Network
	if i == 0 && network != nil {
		if network.DNS != nil {
			r.Topology.Domain = network.DNS.Domain
		}

		if network.Time != nil {
			r.Topology.Timezone = network.Time.Timezone
		}
	}

	if len(h.LeftOut) > 0 {
		r.Report.LeftOut[node.Name] = h.LeftOut
	}

	if len(h.Outside) > 0 {
		r.Report.Outside[node.Name] = h.Outside
	}
}

// readBack is the topology as Virga reads its file, or why Virga refuses to load it.
func (r *Result) readBack() (*topology.Topology, error) {
	file, err := YAML(*r, "")
	if err != nil {
		return nil, err
	}

	t, err := topology.Parse(file)
	if err != nil {
		return nil, err
	}

	return t, t.CheckModules(append([]string{incusosModule, clusterModule}, r.Modules...))
}

// failures are why Virga's own commands would refuse the topology: its file, and the sections with the pools of the cluster section. clashes are the ones of sameNames.
func (r *Result) failures(pools []cluster.PoolSettings, clashes []error) []error {
	var (
		failures []error
		passed   []cluster.PoolSettings
	)

	_, err := r.readBack()
	if err != nil {
		failures = append(failures, err)
	}

	// A check stops at its first failure, so each pool is checked by itself, and the linstor section beside the pools that passed.
	for _, p := range pools {
		_, err := cluster.SettingsOf(r.with(p))
		if err != nil {
			failures = append(failures, err)

			continue
		}

		passed = append(passed, p)
	}

	failures = append(failures, clashes...)
	checked := r.with(passed...)

	_, err = cluster.SettingsOf(checked)
	if err == nil && len(clashes) == 0 {
		// It takes two drives of one name for one drive, which the clashes say better.
		_, err = linstor.SettingsOf(checked)
	}

	if err != nil {
		failures = append(failures, err)
	}

	return failures
}

// with is the topology whose cluster section has pools alone.
func (r *Result) with(pools ...cluster.PoolSettings) *topology.Topology {
	t := *r.Topology
	t.Modules = maps.Clone(t.Modules)
	t.Modules[clusterModule] = cluster.Settings{Pools: pools}

	return &t
}
