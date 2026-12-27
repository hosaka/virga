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

// NoState begins the reason of a host whose instance may be one that Incus gives no state of.
const NoState = "Incus gives no state of "

// Holder is what is known of the instance that has an address of one host.
type Holder struct {
	Instance *Instance // nil when none that runs has one
	Unread   string    // why it isn't known, as when several have one
	Silent   []string  // without the two, those that run and show no address but may have one, as project/name in order
}

// HoldersOf asks once, over all projects, which instance has an address of each of hosts.
//
// settled says that a host without an instance is in none that runs: the cluster's instances were read, each that runs and may have an address showed one, and no host is unread.
// whose says whom the addresses belong to, as "the controller's", and only words the reasons.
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

// Resolve is every IP address of host, an IP address or a name, in order and within RequestTimeout. Without any, unread says why.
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
