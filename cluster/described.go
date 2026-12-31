package cluster

import (
	"cmp"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

// Described is the check cluster.described, which virga cluster described runs.
// It passes when the topology describes the cluster. It compares these parts:
//
//   - Every member is a node of the topology, and every node is a member.
//   - On a real cluster, the address of each member is the address of its node.
//     Port 8443 stands for a port that an address doesn't name. Described
//     doesn't resolve a name, so it passes over a node when one of the two
//     addresses has a host name.
//   - Incus lists every pool of the cluster section.
//   - Each member has the storage that the section gives it, as [CheckStorage]
//     says. When Incus lacks a pool that has no CreatedBy, Described doesn't
//     compare the storage of that pool.
//
// Its error names each difference, on one line, and says what to do about a
// node that isn't a member, a member that isn't a node and a pool that Incus
// lacks. It wraps [model.ErrWontRecover], because waiting changes neither the
// topology nor the cluster.
//
// Described passes over what Virga couldn't read, and [Healthy] or the check
// [incusos.Ready] fails there. It passes when the model has no topology. A pool
// that the section lacks and the quota of a volume are no failure, and
// [Module.Differences] has a line for the quota. [Healthy] doesn't include
// Described, and no operation uses it as a gate.
//
// When no cluster is formed, the error wraps [model.ErrNoCluster]. When the
// cluster didn't list its members, it wraps [model.ErrMembersUnread] and not
// [model.ErrWontRecover], because a later observation can have the list. If the
// cluster section isn't valid, the error has the reason from [SettingsOf].
//
// The model must have the parts of the modules cluster and incusos.
var Described model.Check = func(c *model.Cluster) error {
	err := checkDescribed(c)
	if errors.Is(err, model.ErrMembersUnread) {
		return err
	}

	return model.WontRecover(err)
}

func checkDescribed(c *model.Cluster) error {
	members, err := c.MemberNames()
	if err != nil || c.Topology == nil {
		return err
	}

	errs := membersAreNodes(c.Topology, members)

	if !incusos.From(c).Virtual {
		for _, n := range memberNodes(c) {
			errs = append(errs, sameAddress(n, c.Members[n.Name]))
		}
	}

	return join(append(errs, poolsDescribed(c)...))
}

// memberNodes are the nodes of c's topology that are members.
func memberNodes(c *model.Cluster) []topology.Node {
	return slices.DeleteFunc(slices.Clone(c.Topology.Nodes), func(n topology.Node) bool {
		_, member := c.Members[n.Name]

		return !member
	})
}

// membersAreNodes is one error for the members that t lacks, and one for the nodes of t that aren't members.
func membersAreNodes(t *topology.Topology, members []string) []error {
	var unknown, absent []string

	for _, member := range members {
		if !hasNode(t, member) {
			unknown = append(unknown, member)
		}
	}

	for _, n := range t.Nodes {
		if !slices.Contains(members, n.Name) {
			absent = append(absent, n.Name)
		}
	}

	var errs []error

	switch len(unknown) {
	case 0:
	case 1:
		errs = append(errs, fmt.Errorf("%s is a member and isn't in the topology. Add it to the topology, or remove it from the cluster", unknown[0]))
	default:
		errs = append(errs, fmt.Errorf("%s are members and aren't in the topology. Add them to the topology, or remove them from the cluster", Enumerated(unknown)))
	}

	switch len(absent) {
	case 0:
	case 1:
		errs = append(errs, fmt.Errorf("%s is in the topology and isn't a member. Run virga cluster join %s", absent[0], absent[0]))
	default:
		errs = append(errs, fmt.Errorf("%s are in the topology and aren't members. Run virga cluster join for each of them", Enumerated(absent)))
	}

	return errs
}

// sameAddress holds when m is at the address of its node n, and when one of the two has a host name.
func sameAddress(n topology.Node, m model.Member) error {
	want, wantErr := netip.ParseAddrPort(n.Endpoint())
	has, hasErr := netip.ParseAddrPort(topology.Node{Address: m.Address}.Endpoint())

	if wantErr != nil || hasErr != nil || unmapped(has) == unmapped(want) {
		return nil
	}

	return fmt.Errorf("%s has the address %s in the cluster, and the topology gives it %s", n.Name, has, want)
}

// unmapped is a with an IPv4 address that is written as IPv6, like ::ffff:10.0.0.11, as IPv4.
func unmapped(a netip.AddrPort) netip.AddrPort {
	return netip.AddrPortFrom(a.Addr().Unmap(), a.Port())
}

// poolsDescribed are the differences between the cluster section and the pools of c with their storage.
func poolsDescribed(c *model.Cluster) []error {
	settings, err := SettingsOf(c.Topology)
	if err != nil {
		return []error{err}
	}

	s := From(c)

	var errs []error

	for i, p := range settings.Pools {
		_, there := s.Pools[p.Name]
		if !there && s.PoolsUnread == "" {
			errs = append(errs, lacksPool(p))

			// A bootstrap prepares the storage of a pool that it leaves to the code. Nobody has to have prepared any other.
			if p.CreatedBy != CreatedByCode {
				continue
			}
		}

		for _, n := range memberNodes(c) {
			errs = append(errs, CheckStorage(c, n.Name, settings.PoolSpecs(c.Topology, incusos.From(c).Virtual, n.Name)[i]))
		}
	}

	return errs
}

// quotaDifferences is a line for each volume of a pool with InLocal whose quota isn't the one of the section.
func quotaDifferences(c *model.Cluster) []module.Line {
	if c.Topology == nil {
		return nil
	}

	// Described fails on a section that isn't valid.
	settings, err := SettingsOf(c.Topology)
	if err != nil {
		return nil
	}

	var lines []module.Line

	for i, p := range settings.Pools {
		for _, n := range c.Topology.Nodes {
			if !p.inLocal(n.Name) || incusos.NodeReady(n.Name)(c) != nil {
				continue
			}

			want := settings.PoolSpecs(c.Topology, incusos.From(c).Virtual, n.Name)[i]

			has, there := volumeQuota(c, n.Name, want)
			if there && has != want.Quota {
				lines = append(lines, module.Line{Label: "differs", Text: fmt.Sprintf("the volume %s/%s on %s has %s, and the topology gives it %s. Only a new volume gets the quota of the topology",
					want.Name, want.Volume, n.Name, volumeHas(has), cmp.Or(sizeOf(want.Quota), "none"))})
			}
		}
	}

	return lines
}

// volumeQuota is the quota in bytes of the volume of want on node, 0 without one, and whether node has that volume.
func volumeQuota(c *model.Cluster, node string, want incusos.PoolSpec) (int64, bool) {
	for _, p := range incusos.From(c).Nodes[node].Pools {
		if p.Name == want.Name && slices.Contains(p.Volumes, want.Volume) {
			return p.Quotas[want.Volume], true
		}
	}

	return 0, false
}

// volumeHas is what a volume with a quota of n bytes has.
func volumeHas(n int64) string {
	if n == 0 {
		return "no quota"
	}

	return "a quota of " + sizeOf(n)
}

// sizeOf is the size of n bytes as a topology writes it, "" for 0.
func sizeOf(n int64) string {
	if n == 0 {
		return ""
	}

	return incusos.ByteSize(n)
}

// lacksPool is the error that Incus doesn't list p, with what to do about it.
func lacksPool(p PoolSettings) error {
	if p.CreatedBy == CreatedByCode {
		return fmt.Errorf("Incus has no pool %s, which the topology leaves to the code of this repository. Apply that code", p.Name)
	}

	return fmt.Errorf("Incus has no pool %s. Create it, or take it out of the topology", p.Name)
}

// CheckStorage returns an error when the IncusOS of node doesn't have the
// storage that want describes. want is a spec for node from
// [Settings.PoolSpecs]. If want has Drives, the IncusOS pool must have its Type
// and its Drives, in any order, and no more drives than that. If want has no
// Drives, the IncusOS pool must have its Volume. CheckStorage doesn't compare
// the quota of the volume.
//
// A drive can have several names under /dev/disk/by-id. A drive of want is in
// the IncusOS pool when the pool names it by that ID, or when IncusOS lists a
// drive with that ID as one of the pool.
//
// CheckStorage returns nil when node wasn't read or isn't ready, because Virga
// doesn't know its IncusOS pools then. The model c must have the part of the
// incusos module.
func CheckStorage(c *model.Cluster, node string, want incusos.PoolSpec) error {
	if incusos.NodeReady(node)(c) != nil {
		return nil
	}

	n := incusos.From(c).Nodes[node]
	i := slices.IndexFunc(n.Pools, func(p incusos.Pool) bool { return p.Name == want.Name })

	switch {
	case i < 0:
		return fmt.Errorf("%s has no IncusOS pool %s, and the topology gives it one", node, want.Name)
	case len(want.Drives) > 0:
		return onDrivesOf(node, n.Pools[i], n.Drives, want)
	case !slices.Contains(n.Pools[i].Volumes, want.Volume):
		return fmt.Errorf("%s has no volume %s in IncusOS's pool %s, and the topology puts it there", node, want.Volume, want.Name)
	}

	return nil
}

// onDrivesOf holds when node, which has drives, has the IncusOS pool p with the type and the drives of want.
func onDrivesOf(node string, p incusos.Pool, drives []incusos.Drive, want incusos.PoolSpec) error {
	var errs []error

	if p.Type != want.Type {
		errs = append(errs, fmt.Errorf("%s's IncusOS pool %s has the type %s, and the topology gives it %s", node, p.Name, p.Type, want.Type))
	}

	var wantIDs []string

	differs := len(p.Drives) > len(want.Drives)

	for _, d := range want.Drives {
		id := driveIDOf(d.ID)
		wantIDs = append(wantIDs, cmp.Or(id, "the drive "+d.Name+" without an id"))

		i := slices.IndexFunc(drives, func(has incusos.Drive) bool { return has.ID == d.ID })

		switch {
		case slices.Contains(p.Drives, d.ID):
		case i >= 0:
			differs = differs || drives[i].MemberPool != p.Name
		case id == "":
			differs = true
		default:
			errs = append(errs, fmt.Errorf("%s's IncusOS pool %s lacks the drive %s, which IncusOS doesn't list on %s", node, p.Name, id, node))
		}
	}

	if differs {
		on := "no drive"
		if len(p.Drives) > 0 {
			on = Enumerated(poolDriveIDs(p, drives))
		}

		slices.Sort(wantIDs)
		errs = append(errs, fmt.Errorf("%s's IncusOS pool %s is on %s, and the topology puts it on %s", node, p.Name, on, Enumerated(wantIDs)))
	}

	return join(errs)
}

// poolDriveIDs are the sorted ids that a topology gives the drives of p, a pool of the node that has drives.
//
// A path of p that is no drive's ID is another link to a drive that has p as its pool. It stays when there are more or
// fewer such drives than paths. That is so beside a cache drive, which p leaves out, and a guess could name a drive twice.
func poolDriveIDs(p incusos.Pool, drives []incusos.Drive) []string {
	var ids, links, unnamed []string

	for _, path := range p.Drives {
		if slices.ContainsFunc(drives, func(d incusos.Drive) bool { return d.ID == path }) {
			ids = append(ids, driveIDOf(path))
		} else {
			links = append(links, driveIDOf(path))
		}
	}

	for _, d := range drives {
		if d.MemberPool == p.Name && !slices.Contains(p.Drives, d.ID) {
			unnamed = append(unnamed, driveIDOf(d.ID))
		}
	}

	if len(unnamed) == len(links) {
		links = unnamed
	}

	return slices.Sorted(slices.Values(append(ids, links...)))
}

// driveIDOf is the id that a topology gives the drive at path on a node.
func driveIDOf(path string) string {
	return strings.TrimPrefix(path, incusos.DriveID(false, topology.Drive{}))
}
