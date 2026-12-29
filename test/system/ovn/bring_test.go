//go:build system

package ovn

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"
	"golang.org/x/sync/errgroup"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/test/suite"
)

// The projects beside default. Incus gives one networks of its own only once OVN answers and while it is empty, so that isn't lab.
const (
	lab  = "lab"  // the centrals'
	apps = "apps" // routed's
)

// The networks beside the centrals'. isolated has no uplink, and routed is on uplink, the members' LAN.
const (
	isolated = "isolated"
	routed   = "routed"
	uplink   = "uplink"
)

// The host numbers of the environment's subnet that are given out here, from those it leaves to a repository.
const (
	firstCentral = 101 // of three
	firstRouter  = 111 // what OVN's routers take, up to lastRouter
	lastRouter   = 120
)

// The ports of OVN's databases.
const (
	northboundPort = 6641
	southboundPort = 6642
)

// servicePath is the OVN service in a node's IncusOS API.
const servicePath = "/1.0/services/ovn"

// centralNetwork is the cloud-init network config of a central, with its address, then the gateway as name server and as router.
const centralNetwork = `version: 2
ethernets:
  eth0:
    addresses: [%s/%d]
    nameservers: {addresses: [%s]}
    routes: [{to: 0.0.0.0/0, via: %[3]s}]
`

// centrals are the instances of OVN's centrals.
var centrals = []string{"db-1", "db-2", "db-3"}

// bringUp runs a central on each of members and connects the nodes and Incus to them. It goes by the Incus client and the IncusOS API, so nothing of the module ovn proves itself.
func (o *ovnTest) bringUp(t *testing.T, members ...string) {
	t.Helper()

	e := suite.Open(t, o.Name)
	srv := suite.NodeClient(t, e, "node-1")

	createProject(t, srv, lab, nil)

	err := runCentrals(t.Context(), e, srv.UseProject(lab), members, installer(t))
	if err != nil {
		t.Fatal(err)
	}

	for _, n := range e.Topology.Nodes {
		err := enableService(t.Context(), engine.ForEnv(e), n.Name, connection(e, southboundPort))
		if err != nil {
			t.Fatalf("switching %s's OVN service on: %v", n.Name, err)
		}
	}

	server, etag, err := srv.GetServer()
	if err != nil {
		t.Fatal(err)
	}

	put := server.Writable()
	put.Config["network.ovn.northbound_connection"] = connection(e, northboundPort)

	err = srv.UpdateServer(put, etag)
	if err != nil {
		t.Fatalf("connecting Incus to OVN: %v", err)
	}
}

// createProject creates a project with config beside Incus's defaults.
func createProject(t *testing.T, srv incus.InstanceServer, name string, config map[string]string) {
	t.Helper()

	err := srv.CreateProject(api.ProjectsPost{Name: name, ProjectPut: api.ProjectPut{Config: config}})
	if err != nil {
		t.Fatalf("creating the project %s: %v", name, err)
	}
}

// installer is the command that installs a central, up to the arguments that differ between them: the example's script and the series of OVN that the members of the release under test run.
func installer(t *testing.T) []string {
	t.Helper()

	script, err := os.ReadFile(filepath.Join(suite.Checkout(t), "examples/cluster-ovn/virga/centrals/install.sh"))
	if err != nil {
		t.Fatal(err)
	}

	store, version := suite.Store(), suite.Release(t)

	_, err = store.Ensure(t.Context(), version)
	if err != nil {
		t.Fatal(err)
	}

	host, err := store.Package(t.Context(), version, "ovn-host")
	if err != nil {
		t.Fatal(err)
	}

	// 1:26.09.0-amd64-debian13-202609211807 is of the series 26.09.
	parts := strings.Split(strings.TrimPrefix(host, "1:"), ".")
	if len(parts) < 3 {
		t.Fatalf("release %s has ovn-host %q, want a version that begins as 1:26.09.0", version, host)
	}

	return []string{"sh", "-c", string(script), "install.sh", parts[0] + "." + parts[1]}
}

// runCentrals creates a central on each of members and then installs OVN in all of them at once, since the first makes the databases and the others join it.
func runCentrals(ctx context.Context, e *env.Env, srv incus.InstanceServer, members, install []string) error {
	created, createCtx := errgroup.WithContext(ctx)

	for i, member := range members {
		created.Go(func() error { return createCentral(createCtx, e, srv, i, member) })
	}

	err := created.Wait()
	if err != nil {
		return err
	}

	installed, installCtx := errgroup.WithContext(ctx)

	for i := range members {
		join := address(e, firstCentral)
		if i == 0 {
			join = ""
		}

		command := append(install[:len(install):len(install)], address(e, firstCentral+i), join, connection(e, northboundPort), connection(e, southboundPort))

		installed.Go(func() error {
			_, err := execute(installCtx, srv, centrals[i], command...)

			return err
		})
	}

	return installed.Wait()
}

// createCentral starts the central of the number given, from 0, on member. A volume on the member's own pool is all that keeps it there.
func createCentral(ctx context.Context, e *env.Env, srv incus.InstanceServer, number int, member string) error {
	name := centrals[number]

	err := srv.UseTarget(member).CreateStoragePoolVolume("data", api.StorageVolumesPost{Name: name, Type: "custom"})
	if err != nil {
		return fmt.Errorf("creating the volume %s on %s: %w", name, member, err)
	}

	config := map[string]string{"cloud-init.network-config": fmt.Sprintf(centralNetwork, address(e, firstCentral+number), e.Subnet.Bits(), e.Gateway())}
	devices := map[string]map[string]string{
		"eth0": {"type": "nic", "nictype": "bridged", "parent": uplink},
		"data": {"type": "disk", "path": "/data", "pool": "data", "source": name},
	}

	err = launch(ctx, srv.UseTarget(member), name, "debian/13/cloud", config, devices)
	if err != nil {
		return err
	}

	_, err = execute(ctx, srv, name, "cloud-init", "status", "--wait")

	return err
}

// launch starts a container from an image of the public image server, on the member srv targets, with its root disk on the pool data.
func launch(ctx context.Context, srv incus.InstanceServer, name, image string, config map[string]string, devices map[string]map[string]string) error {
	devices["root"] = map[string]string{"type": "disk", "path": "/", "pool": "data"}

	op, err := srv.CreateInstance(api.InstancesPost{
		Name:        name,
		Type:        api.InstanceTypeContainer,
		Start:       true,
		Source:      api.InstanceSource{Type: "image", Alias: image, Server: "https://images.linuxcontainers.org", Protocol: "simplestreams"},
		InstancePut: api.InstancePut{Profiles: []string{}, Config: config, Devices: devices},
	})
	if err == nil {
		err = op.WaitContext(ctx)
	}

	if err != nil {
		return fmt.Errorf("starting the container %s: %w", name, err)
	}

	return nil
}

// execute runs command in an instance of srv's project and is its stdout. It fails with the stderr unless the command exits with 0.
func execute(ctx context.Context, srv incus.InstanceServer, instance string, command ...string) (string, error) {
	var stdout, stderr bytes.Buffer

	code, err := cluster.Exec(ctx, srv, instance, command, &stdout, &stderr)
	if err == nil && code != 0 {
		err = fmt.Errorf("exit code %d: %s", code, &stderr)
	}

	if err != nil {
		return "", fmt.Errorf("%s in %s: %w", command[0], instance, err)
	}

	return stdout.String(), nil
}

// enableService switches node's OVN service on with the southbound database.
func enableService(ctx context.Context, target *module.Target, node, database string) error {
	client, err := nodeClient(target, node)
	if err != nil {
		return err
	}

	return client.Do(ctx, http.MethodPut, servicePath, osapi.ServiceOVN{Config: osapi.ServiceOVNConfig{Enabled: true, Database: database}}, nil)
}

// nodeClient is a client for the IncusOS API of node at its own address.
func nodeClient(target *module.Target, node string) (*incusos.Client, error) {
	return incusos.NewClient(target, incusos.Endpoint{Name: node, Address: target.Addresses[node]})
}

// createIsolated creates the network isolated, in the project default.
func createIsolated(t *testing.T, srv incus.InstanceServer) {
	t.Helper()

	createNetwork(t, srv, isolated, "ovn", map[string]string{"network": "none", "ipv4.address": "10.42.0.1/24", "ipv6.address": "none"})
}

// createRouted creates the uplink on every member of e, and the network routed on it in the project apps, which has networks of its own.
func createRouted(t *testing.T, e *env.Env, srv incus.InstanceServer) {
	t.Helper()

	for _, n := range e.Topology.Nodes {
		createNetwork(t, srv.UseTarget(n.Name), uplink, "physical", map[string]string{"parent": uplink})
	}

	createNetwork(t, srv, uplink, "physical", map[string]string{
		"ipv4.gateway":    netip.PrefixFrom(e.Gateway(), e.Subnet.Bits()).String(),
		"ipv4.ovn.ranges": address(e, firstRouter) + "-" + address(e, lastRouter),
		"dns.nameservers": e.Gateway().String(),
	})

	createProject(t, srv, apps, map[string]string{"features.networks": "true"})
	createNetwork(t, srv.UseProject(apps), routed, "ovn", map[string]string{"network": uplink, "ipv4.address": "10.43.0.1/24", "ipv4.nat": "true", "ipv6.address": "none"})
}

// createNetwork creates a network in srv's project, or an uplink's part on the member srv targets.
func createNetwork(t *testing.T, srv incus.InstanceServer, name, kind string, config map[string]string) {
	t.Helper()

	err := srv.CreateNetwork(api.NetworksPost{Name: name, Type: kind, NetworkPut: api.NetworkPut{Config: config}})
	if err != nil {
		t.Fatalf("creating the network %s: %v", name, err)
	}
}

// connection is how OVN's clients take a database of the three centrals, "tcp:10.0.0.101:6642,tcp:10.0.0.102:6642,tcp:10.0.0.103:6642".
func connection(e *env.Env, port int) string {
	each := make([]string, len(centrals))
	for i := range centrals {
		each[i] = fmt.Sprintf("tcp:%s:%d", address(e, firstCentral+i), port)
	}

	return strings.Join(each, ",")
}

// address is the address with the host number given in e's subnet.
func address(e *env.Env, number int) string {
	a := e.Subnet.Masked().Addr().As4()
	a[3] = byte(number)

	return netip.AddrFrom4(a).String()
}
