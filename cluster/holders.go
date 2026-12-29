package cluster

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// NoState is the text that the Unread of a [Holder] starts with when Incus gave
// no state of an instance that runs, so that instance may be the one that has
// the address. Test for it with [strings.HasPrefix].
const NoState = "Incus gives no state of "

// Holder is what [HoldersOf] found out about the instance that has an address
// of one host. At most one of its fields is set.
type Holder struct {
	// Instance is the instance that has an address of the host. Only its
	// Project, Name, Member and Status are set. It is nil when no instance
	// shows such an address, and when Unread says why the instance isn't
	// known.
	Instance *Instance

	// Unread says why the instance isn't known: the host didn't resolve,
	// the instances couldn't be read, several instances have the address,
	// or Incus gave no state of an instance that runs. In the last case it
	// starts with NoState. It is "" otherwise.
	Unread string

	// Silent lists the instances that run and show no address, although
	// each has a device that can carry a network. One of them may have the
	// address of the host. Each entry is <project>/<name>, and the list is
	// sorted. It is set only when Instance is nil and Unread is "".
	Silent []string
}

// HoldersOf finds the instance that has an address of each of hosts. A module
// calls it when it knows only the address of a service and must learn which
// instance of the cluster the service runs in.
//
// Each of hosts is an IP address or a host name, which HoldersOf resolves with
// [Resolve]. Then it reads the instances of every project with their state
// through the cluster, in one GET request within [module.RequestTimeout], and
// looks for the addresses of each host among the addresses of the instances. If
// several instances have an address of one host, and some of them are in the
// project default, only those in default count.
//
// holders has a [Holder] for each of hosts. settled is true when the search is
// complete, so a host whose Holder has no Instance is in no instance that runs.
// For that, every host resolved, the instances of the cluster were read, each
// instance that runs and can have an address showed one, and no Holder has an
// Unread. If settled is false, a host without an Instance can still be in an
// instance of the cluster.
//
// whose says whose addresses these are, in words such as "the controller's".
// HoldersOf uses it only in the text of an Unread.
//
// c is the model of the cluster, and it must have the part of the cluster
// module, as for [From]. In the Observe of your module, that is the model that
// Virga gives you when the Reads of the module names "cluster".
func HoldersOf(ctx context.Context, t *module.Target, c *model.Cluster, whose string, hosts []string) (holders map[string]Holder, settled bool) {
	holders = map[string]Holder{}
	addresses := map[string][]string{} // of each host that resolves

	for _, host := range hosts {
		found, unread := Resolve(ctx, host)
		if unread != "" {
			holders[host] = Holder{Unread: whose + " address isn't known: " + unread}

			continue
		}

		addresses[host] = found
	}

	if len(addresses) == 0 {
		return holders, false
	}

	answer, unread := readStates(ctx, t, c)
	if unread != "" {
		for host := range addresses {
			holders[host] = Holder{Unread: unread}
		}

		return holders, false
	}

	stateless, silent, told := unseen(From(c).Instances, answer)
	settled = From(c).Unread == "" && told && len(holders) == 0

	for host, found := range addresses {
		h := holderOf(whose, found, answer, stateless, silent)
		holders[host] = h
		settled = settled && h.Unread == ""
	}

	return holders, settled
}

// Resolve returns the IP addresses of host as text, sorted and each one once.
// host is a host name or an IP address, and the lookup has
// [module.RequestTimeout].
//
// If the lookup fails, addresses is empty and unread says why, on one line.
// Otherwise unread is "".
func Resolve(ctx context.Context, host string) (addresses []string, unread string) {
	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	found, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return []string{}, module.WhyUnread(ctx, "the lookup of "+host, err)
	}

	for i := range found {
		found[i] = found[i].Unmap()
	}

	slices.SortFunc(found, netip.Addr.Compare)

	for _, address := range slices.Compact(found) {
		addresses = append(addresses, address.String())
	}

	return addresses, ""
}

// readStates reads the instances of every project with their state, within RequestTimeout.
func readStates(ctx context.Context, t *module.Target, c *model.Cluster) (answer []api.InstanceFull, unread string) {
	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	srv, err := t.Cluster(ctx, c)
	if err == nil {
		answer, err = srv.GetInstancesFullAllProjects(api.InstanceTypeAny)
	}

	if err != nil {
		return nil, module.WhyUnread(ctx, "the read of the instances' addresses", err)
	}

	return answer, ""
}

// holderOf is what answer, the instances it has no state of and the silent ones tell of a host with addresses.
func holderOf(whose string, addresses []string, answer []api.InstanceFull, stateless, silent []string) Holder {
	found := instancesAt(addresses, answer)

	switch {
	case len(found) == 1:
		return Holder{Instance: &found[0]}
	case len(found) > 1:
		return Holder{Unread: fmt.Sprintf("several instances have the address %s: %s", strings.Join(addresses, " or "), strings.Join(sortedRefs(found), " and "))}
	case len(stateless) > 0:
		return Holder{Unread: fmt.Sprintf("%s%s, which may have %s address", NoState, strings.Join(stateless, ", "), whose)}
	}

	return Holder{Silent: silent}
}

// instancesAt are those of answer that have one of addresses, of the project default alone when one of them is in it.
func instancesAt(addresses []string, answer []api.InstanceFull) []Instance {
	var found []Instance

	for _, i := range answer {
		if slices.ContainsFunc(addressesIn(i.State), func(a string) bool { return slices.Contains(addresses, a) }) {
			found = append(found, Instance{Project: i.Project, Name: i.Name, Member: i.Location, Status: i.Status})
		}
	}

	inDefault := slices.DeleteFunc(slices.Clone(found), func(i Instance) bool { return i.Project != api.ProjectDefaultName })
	if len(inDefault) > 0 {
		return inDefault
	}

	return found
}

// unseen are the instances that run and that answer has no state of, and the silent ones, which show no address and may have one, both as project/name in order. Incus leaves one that moves out of its answer. told is set when answer tells the addresses of every one that runs, there or in listed.
func unseen(listed []Instance, answer []api.InstanceFull) (stateless, silent []string, told bool) {
	known := map[string]bool{} // by project/name, whether answer tells its addresses

	for _, i := range answer {
		ref := i.Project + "/" + i.Name
		known[ref] = len(addressesIn(i.State)) > 0 || i.State != nil && !mayHaveAddress(i)

		switch {
		case known[ref] || i.Status == api.Stopped.String():
		case i.State == nil:
			stateless = append(stateless, ref)
		default:
			silent = append(silent, ref)
		}
	}

	told = true

	for _, ref := range sortedRefs(running(listed)) {
		tells, answered := known[ref]
		told = told && tells

		if !answered {
			stateless = append(stateless, ref)
		}
	}

	slices.Sort(stateless)
	slices.Sort(silent)

	return stateless, silent, told && len(stateless) == 0 && len(silent) == 0
}

// mayHaveAddress reports whether i has a device that can carry a network. One of type usb doesn't count, since a token in a virtual machine would then block every power-off.
func mayHaveAddress(i api.InstanceFull) bool {
	for _, device := range i.ExpandedDevices {
		if slices.Contains([]string{"nic", "infiniband", "pci"}, device["type"]) {
			return true
		}
	}

	return false
}

// sortedRefs are instances as project/name, in order.
func sortedRefs(instances []Instance) []string {
	refs := make([]string, len(instances))
	for n, i := range instances {
		refs[n] = i.ref()
	}

	slices.Sort(refs)

	return refs
}

// addressesIn are the addresses of an instance in state but those for itself alone or its link, none without a state.
func addressesIn(state *api.InstanceState) []string {
	if state == nil {
		return nil
	}

	var addresses []string

	for _, network := range state.Network {
		for _, a := range network.Addresses {
			if a.Scope == "global" {
				addresses = append(addresses, a.Address)
			}
		}
	}

	return addresses
}
