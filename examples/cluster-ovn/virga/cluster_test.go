//go:build virga

package main

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	incus "github.com/lxc/incus/v7/client"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/harness"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/ovn"
)

// TestAppsReachEachOtherOverOVN has the apps on the OVN network reach each other and the LAN's gateway as soon as each operation is done: the setup, the reboot of a member with one of OVN's centrals, and a power-off and a power-on.
func TestAppsReachEachOtherOverOVN(t *testing.T) {
	c := harness.Start(t, setup, platform, nil)

	c.Check(t, cluster.Healthy)
	requireOVN(t, c)
	requireChassisStatus(t, c)
	requireReach(t, c)

	c.Do(t, incusos.Reboot.With(incusos.RebootArgs{Member: "node-1"}))
	requireOVN(t, c)
	requireReach(t, c)

	c.PowerCycle(t)
	requireOVN(t, c)
	requireReach(t, c)
}

// requireOVN fails the test unless OVN is whole now: its databases, its chassis and its networks. The operation before has waited for it, so this doesn't.
func requireOVN(t *testing.T, c *harness.Cluster) {
	t.Helper()

	c.Check(t, func(m *model.Cluster) error {
		return errors.Join(ovn.RaftComplete(m), ovn.ChassisComplete(m), ovn.NetworksStarted(m))
	})
}

// requireChassisStatus fails the test unless ovn's status says that every node is a chassis.
func requireChassisStatus(t *testing.T, c *harness.Cluster) {
	t.Helper()

	status := c.Status(t, ovn.Module{})
	column := slices.Index(status.Header, "CHASSIS")
	if column < 0 || len(status.Rows) == 0 {
		t.Fatalf("ovn's status has %q and %d rows, want a row for each node with CHASSIS", status.Header, len(status.Rows))
	}

	for _, row := range status.Rows {
		if row[column] != "yes" {
			t.Fatalf("ovn's status has %q with the row %q, want the CHASSIS yes", status.Header, row)
		}
	}
}

// requireReach fails the test unless web, on one member, reaches db on another, and the LAN's gateway. It doesn't try again, since an operation ends only once the networks are up.
func requireReach(t *testing.T, c *harness.Cluster) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	target := c.Target()

	srv, err := target.Incus(ctx, "https://"+target.Addresses["node-1"])
	if err != nil {
		t.Fatal(err)
	}

	// A container asks for its address once it runs, so it can be there a little after the operation's end.
	_, err = addressOf(ctx, srv, "web")
	if err != nil {
		t.Fatal(err)
	}

	db, err := addressOf(ctx, srv, "db")
	if err != nil {
		t.Fatal(err)
	}

	ping(ctx, t, srv, "web", db)
	ping(ctx, t, srv, "web", c.Gateway().String())
}

// addressOf is the instance's IPv4 address, for which it has 30 seconds.
func addressOf(ctx context.Context, srv incus.InstanceServer, instance string) (string, error) {
	deadline := time.Now().Add(30 * time.Second)

	for {
		state, _, err := srv.GetInstanceState(instance)
		if err != nil {
			return "", err
		}

		for _, address := range state.Network["eth0"].Addresses {
			ip, err := netip.ParseAddr(address.Address)
			if err == nil && ip.Is4() {
				return address.Address, nil
			}
		}

		if time.Now().After(deadline) {
			return "", fmt.Errorf("%s has no IPv4 address after 30 seconds", instance)
		}

		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// ping fails the test unless the address answers each of three pings from the instance.
func ping(ctx context.Context, t *testing.T, srv incus.InstanceServer, instance, address string) {
	t.Helper()

	var out strings.Builder

	code, err := cluster.Exec(ctx, srv, instance, []string{"ping", "-c", "3", "-W", "2", address}, &out, &out)
	if err != nil || code != 0 || !strings.Contains(out.String(), "3 packets transmitted, 3 packets received") {
		t.Fatalf("ping of %s in %s exited with %d, %v, want 3 of 3 answered:\n%s", address, instance, code, err, &out)
	}

	t.Logf("%s reaches %s, 3 of 3 pings answered", instance, address)
}
