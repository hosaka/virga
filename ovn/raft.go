package ovn

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"

	incus "github.com/lxc/incus/v7/client"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// connectionKey is the server config key with the northbound database Incus uses, an address for each central.
const connectionKey = "network.ovn.northbound_connection"

// noLeader is the leader a server names while it knows none.
const noLeader = "unknown"

// The commands that ask a central's servers for the state of their rafts.
var (
	northboundStatus = []string{"ovs-appctl", "--timeout=5", "-t", "/run/ovn/ovnnb_db.ctl", "cluster/status", "OVN_Northbound"}
	southboundStatus = []string{"ovs-appctl", "--timeout=5", "-t", "/run/ovn/ovnsb_db.ctl", "cluster/status", "OVN_Southbound"}
)

// connectionOf is the connection of c's Incus to the northbound database, "" when it has none and when no member of the cluster answered.
func connectionOf(c *model.Cluster) string {
	if c.Server == nil {
		return ""
	}

	return c.Server.Config[connectionKey]
}

// addresses are the hosts connection names, in its order.
func addresses(connection string) ([]string, error) {
	var hosts []string

	for entry := range strings.SplitSeq(connection, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}

		scheme, address, _ := strings.Cut(entry, ":")

		host, _, err := net.SplitHostPort(address)
		if err != nil || host == "" || (scheme != "tcp" && scheme != "ssl") {
			return nil, fmt.Errorf("%s: %q isn't an address like tcp:10.0.0.101:6641", connectionKey, entry)
		}

		hosts = append(hosts, host)
	}

	if len(hosts) == 0 {
		return nil, errors.New(connectionKey + " names no central")
	}

	return hosts, nil
}

// readRafts sets both rafts of each of centrals, all read at once. Nothing is asked of one that isn't known to run.
func readRafts(ctx context.Context, t *module.Target, c *model.Cluster, centrals []Central) {
	var wg sync.WaitGroup

	for i := range centrals {
		central := &centrals[i]

		if central.Unread != "" {
			central.Northbound.Unread, central.Southbound.Unread = central.Unread, central.Unread

			continue
		}

		wg.Go(func() { central.Northbound, central.Southbound = readCentral(ctx, t, c, *central) })
	}

	wg.Wait()
}

// readCentral reads both rafts on central within RequestTimeout.
func readCentral(ctx context.Context, t *module.Target, c *model.Cluster, central Central) (northbound, southbound Raft) {
	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	srv, err := t.Cluster(ctx, c)
	if err != nil {
		unread := Raft{Unread: module.WhyUnread(ctx, "the central's read", err)}

		return unread, unread
	}

	return readRaft(ctx, srv, central, northboundStatus), readRaft(ctx, srv, central, southboundStatus)
}

// readRaft is the raft that command asks for in central.
func readRaft(ctx context.Context, srv incus.InstanceServer, central Central, command []string) Raft {
	output, err := run(ctx, srv, central, command)
	if err != nil {
		return Raft{Unread: module.WhyUnread(ctx, "the central's read", err)}
	}

	return parseStatus(output)
}

// run is what command printed in central's instance. When it fails the error is what it said.
func run(ctx context.Context, srv incus.InstanceServer, central Central, command []string) (string, error) {
	var stdout, stderr bytes.Buffer

	code, err := cluster.Exec(ctx, srv.UseProject(central.Project), central.Instance, command, &stdout, &stderr)
	if err != nil {
		return "", fmt.Errorf("%s: %w", command[0], err)
	}

	if code != 0 {
		return "", errors.New(cmp.Or(strings.TrimSpace(stderr.String()), fmt.Sprintf("%s ended with exit code %d", command[0], code)))
	}

	return stdout.String(), nil
}

// parseStatus is the raft of a server's answer to cluster/status, unread when that has no status.
func parseStatus(output string) Raft {
	var r Raft

	state, servers, _ := strings.Cut(output, "\nServers:\n")

	for line := range strings.Lines(state) {
		name, value, _ := strings.Cut(strings.TrimSpace(line), ": ")

		switch name {
		case "Status":
			r.Status = value
		case "Leader":
			r.Leader = value
		}
	}

	if r.Status == "" {
		first, _, _ := strings.Cut(strings.TrimSpace(output), "\n")

		return Raft{Unread: strings.TrimSuffix("no status in the answer: "+first, ": ")}
	}

	// A server's line is "    4f10 (4f10 at tcp:10.0.0.103:6643) next_index=7 …".
	for line := range strings.Lines(servers) {
		_, server, ok := strings.Cut(line, " at ")
		if ok {
			address, _, _ := strings.Cut(server, ")")
			r.Servers = append(r.Servers, address)
		}
	}

	slices.Sort(r.Servers)

	return r
}

// led reports whether the server knows a leader of its raft.
func (r Raft) led() bool {
	return r.Leader != "" && r.Leader != noLeader
}
