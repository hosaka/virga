package intake

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
)

// Code is what Roots says of the infrastructure code in the working directory.
type Code struct {
	Roots    []Root
	Tracked  bool
	Unlisted error // why git didn't list the files, nil when it did
}

// Print writes the output of virga init --cluster remote for r and code, once virga/ is there. It leaves an empty part out.
func Print(w io.Writer, remote string, r Result, code Code) error {
	var parts []string

	for _, lines := range [][]string{
		{created(r)},
		leftOutLines(r.Report.LeftOut),
		poolLines(r.Report, code.Roots),
		{r.Report.Release},
		append(outsideLines(r.Report.Outside, r.Report.Nodes), leftOutNetworkLines(r.Report.LeftOutNetworks)...),
		code.lines(),
		{fmt.Sprintf("next: virga status --cluster %s compares the topology with the cluster, and virga test builds a virtual copy", remote)},
	} {
		if len(lines) > 0 {
			parts = append(parts, strings.Join(lines, "\n")+"\n")
		}
	}

	_, err := io.WriteString(w, strings.Join(parts, "\n"))

	return err
}

func created(r Result) string {
	nodes := "1 node"
	if r.Report.Nodes != 1 {
		nodes = fmt.Sprintf("%d nodes", r.Report.Nodes)
	}

	return fmt.Sprintf("created virga/ with the topology %s and one test. The topology has %s", r.Topology.Name, nodes)
}

func leftOutLines(paths map[string][]string) []string {
	return under("these secret fields were left out of the topology. Put each value in, or remove the field:", byNode(paths))
}

// poolLines are the pools of the sections, the code that can create them, the pools that no section has, and the notes on LINSTOR and on the quotas.
func poolLines(r Report, roots []Root) []string {
	var lines []string

	onLINSTOR := func(pool string) bool {
		return slices.ContainsFunc(r.LeftOutPools, func(p cluster.LeftOutPool) bool { return p.Name == pool && p.Driver == linstorModule })
	}

	for _, pool := range r.Pools {
		creates := "bootstrap"
		if onLINSTOR(pool) {
			creates = "virga linstor setup"
		}

		lines = append(lines, fmt.Sprintf("%s creates the pool %s on a virtual copy. If the code of this repository creates it, set created_by: code for the pool", creates, pool))
	}

	var files []string
	for _, root := range roots {
		files = append(files, root.PoolFiles...)
	}

	if len(files) > 0 {
		lines = append(lines, "the code of this repository has an incus_storage_pool resource in "+strings.Join(sortedSet(files), ", "))
	}

	for _, p := range r.LeftOutPools {
		// The linstor section has the pool.
		if !slices.Contains(r.Pools, p.Name) {
			lines = append(lines, leftOutPoolLine(p))
		}
	}

	lines = append(lines, under("notes on LINSTOR:", r.LINSTOR)...)

	return append(lines, under("notes on the pools:", r.Quotas)...)
}

func leftOutPoolLine(p cluster.LeftOutPool) string {
	var why string

	switch p.Driver {
	case linstorModule:
		why = "the topology has no linstor section"
	case "zfs":
		why = "the cluster section can't have a pool with the name of IncusOS's own pool"
	default:
		why = "the cluster section has zfs pools only"
	}

	line := fmt.Sprintf("the pool %s with the driver %s isn't in the topology, because %s", p.Name, p.Driver, why)
	if p.Sources == nil {
		return line
	}

	var sources []string

	for _, member := range slices.Sorted(maps.Keys(p.Sources)) {
		source := p.Sources[member]
		if source == "" {
			source = "empty"
		}

		sources = append(sources, source+" on "+member)
	}

	return line + ". Its source is " + strings.Join(sources, ", ") + ". Virga refuses a join until a module of this repository answers for the pool"
}

// outsideLines are the paths of IncusOS that the topology has no place for, by node, of a cluster of so many nodes.
func outsideLines(paths map[string][]string, nodes int) []string {
	onNodes := maps.Clone(paths)

	var named []string

	shared := onEveryNode(onNodes, nodes)
	for _, path := range shared {
		named = append(named, "every node: "+path)
	}

	for node, own := range onNodes {
		onNodes[node] = slices.DeleteFunc(slices.Clone(own), func(path string) bool { return slices.Contains(shared, path) })
	}

	return under("the topology has no place for this configuration of IncusOS, so a new node lacks it:", append(named, byNode(onNodes)...))
}

// leftOutNetworkLines name each physical network that the cluster section lacks, with what its members have as the parent.
func leftOutNetworkLines(networks []cluster.LeftOutNetwork) []string {
	var lines []string

	for _, n := range networks {
		lines = append(lines, leftOutNetworkLine(n))
	}

	return lines
}

// leftOutNetworkLine says that a join is refused for a Created network alone, since a join passes over every other one.
func leftOutNetworkLine(n cluster.LeftOutNetwork) string {
	start := "the topology has no place for the physical network " + n.Name

	if n.Status == api.NetworkStatusCreated {
		return fmt.Sprintf("%s, whose parent %s. Virga refuses a join to the cluster, and a virtual copy lacks the network", start, parentsOf(n))
	}

	parents := "Its parent " + parentsOf(n)
	if noParent(n) {
		parents = "No member has a parent for it"
	}

	return fmt.Sprintf("%s, which is %s for the cluster. %s. A virtual copy lacks the network", start, n.Status, parents)
}

// noParent holds when every member's parent was read and none is set.
func noParent(n cluster.LeftOutNetwork) bool {
	return len(n.Unread) == 0 && !slices.ContainsFunc(slices.Collect(maps.Values(n.Parents)), func(parent string) bool { return parent != "" })
}

// parentsOf is what follows "parent": the members by their parent of n, those without one, and then those whose parent wasn't read by the reason.
func parentsOf(n cluster.LeftOutNetwork) string {
	set := maps.Clone(n.Parents)
	maps.DeleteFunc(set, func(_, parent string) bool { return parent == "" })
	phrases := onMembers(set, func(parent, members string) string { return parent + " on " + members })

	var unset []string

	for _, member := range slices.Sorted(maps.Keys(n.Parents)) {
		if n.Parents[member] == "" {
			unset = append(unset, member)
		}
	}

	if len(unset) > 0 {
		phrases = append(phrases, "isn't set on "+cluster.Enumerated(unset))
	}

	phrases = append(phrases, onMembers(n.Unread, func(why, members string) string {
		if why == "" {
			return "not read on " + members
		}

		return "not read on " + members + ": " + why
	})...)

	verb := "is "
	if len(set) == 0 && len(unset) > 0 {
		verb = ""
	}

	return verb + cluster.Enumerated(phrases)
}

// onMembers has a phrase for each value of byMember with the members that have it, in the order of the first of them.
func onMembers(byMember map[string]string, phrase func(value, members string) string) []string {
	var values []string

	members := map[string][]string{} // by value

	for _, member := range slices.Sorted(maps.Keys(byMember)) {
		value := byMember[member]
		if members[value] == nil {
			values = append(values, value)
		}

		members[value] = append(members[value], member)
	}

	phrases := make([]string, len(values))
	for i, value := range values {
		phrases[i] = phrase(value, cluster.Enumerated(members[value]))
	}

	return phrases
}

// onEveryNode are the paths that every node of a cluster of so many nodes has, in the order of the first node, and none for a cluster of one node.
func onEveryNode(paths map[string][]string, nodes int) []string {
	if nodes < 2 || len(paths) < nodes {
		return nil
	}

	shared := slices.Clone(paths[slices.Min(slices.Collect(maps.Keys(paths)))])
	for _, own := range paths {
		shared = slices.DeleteFunc(shared, func(path string) bool { return !slices.Contains(own, path) })
	}

	return shared
}

// lines are the report on each root, or why there is none.
func (c Code) lines() []string {
	switch {
	case c.Unlisted != nil:
		return []string{"the files of this repository couldn't be listed, so there is no report on its infrastructure code: " + strings.Join(strings.Fields(c.Unlisted.Error()), " ")}
	case !c.Tracked:
		return []string{"git tracks no file in this directory, so there is no report on its infrastructure code"}
	}

	var lines []string
	for _, root := range c.Roots {
		lines = append(lines, root.lines()...)
	}

	if len(c.Roots) > 1 {
		lines = append(lines, "one of these directories can be a module that no code of this repository uses. The seam manifest names the one root that the tests apply")
	}

	return lines
}

func (r Root) lines() []string {
	var needs []string

	for _, need := range []struct {
		what  string
		names []string
	}{
		{"files of values, each of which the seam manifest has to name", r.ValueFiles},
		{"files of values that git ignores, which the seam manifest has to write for a copy", r.Ignored},
		{"providers", r.Providers},
		{"names of members in resources, and not in a placement file", r.MemberNames},
		{"files with an incus_storage_pool resource", r.PoolFiles},
		{"code that this report doesn't cover", r.Unread},
	} {
		if len(need.names) > 0 {
			needs = append(needs, need.what+": "+strings.Join(need.names, ", "))
		}
	}

	at := r.Path
	if at == "." {
		at = "this directory"
	}

	if len(needs) == 0 {
		return []string{"the infrastructure code in " + at + " has nothing to report"}
	}

	return under("the infrastructure code in "+at+":", needs)
}

// byNode is a line for each path of each node, by the name of the node.
func byNode(paths map[string][]string) []string {
	var lines []string

	for _, node := range slices.Sorted(maps.Keys(paths)) {
		for _, path := range paths[node] {
			lines = append(lines, node+": "+path)
		}
	}

	return lines
}

// under is heading with the lines indented under it, nothing when there are no lines.
func under(heading string, lines []string) []string {
	if len(lines) == 0 {
		return nil
	}

	all := []string{heading}
	for _, line := range lines {
		all = append(all, "  "+line)
	}

	return all
}
