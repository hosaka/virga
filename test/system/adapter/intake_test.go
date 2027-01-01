//go:build system

package adapter

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	osseed "github.com/lxc/incus-os/incus-osd/api/seed"
	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"
	"go.yaml.in/yaml/v4"

	"hosaka.cc/virga"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/harness"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/harnessenv"
	"hosaka.cc/virga/internal/seed"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/test/suite"
	"hosaka.cc/virga/topology"
)

// intakeTopology is the cluster that TestAdapterInitFromACluster imports, without its name. An import names a drive after its pool, so this drive has another name.
const intakeTopology = `
domain: virga.test
nodes:
  - {name: node-1, drives: [{name: disk}]}
  - {name: node-2}
  - {name: node-3}
modules:
  cluster:
    pools:
      - {name: data, driver: zfs, drives: [disk], in_local: [node-2, node-3], local_quota: 2GiB}
    networks:
      - {name: uplink, parent: uplink}
`

// uplink is the physical network of intakeTopology, and its parent on every member.
const uplink = "uplink"

// The secret that secretNode has in its provider's configuration before the import.
const (
	secretNode = "node-1"
	secretKey  = "server_token"
	secret     = "secret-value-1"

	secretPath = "provider.config." + secretKey
)

// outsideHardware is what the import names on every node that the topology has no place for: the port that the engine gives the fallback listener after the install.
const outsideHardware = "fallback_listener.listen_address"

// virtualReasons are why IncusOS calls a virtual node degraded. incusos.trusted passes over them on an environment alone.
var virtualReasons = []string{"using swtpm", "incus-agent is/was fully enabled"}

// intakeTest is the repository whose virga/ describes the running cluster of e, each step working on what the ones before it left.
type intakeTest struct {
	*adapterTest

	e        *env.Env
	remote   string             // the cluster's, in the client configuration of the test's own
	imported *topology.Topology // what virga init wrote
}

// TestAdapterInitFromACluster reads the topology of a virtual cluster through a remote, as of a real one, and compares it with what built the cluster.
func TestAdapterInitFromACluster(t *testing.T) {
	n := suite.Name(t)

	built, err := topology.Parse([]byte("name: " + n + intakeTopology))
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("VIRGA_ENV", n)

	i := &intakeTest{adapterTest: newAdapterTest(t, n)}
	i.build(t)

	c := harness.Start(t, virga.Setup{Modules: suite.Modules(), Layers: []layer.Layer{cluster.Clustered}, Topology: built}, cluster.Clustered, nil)

	i.e = harnessenv.Of(c)
	i.incusConf, i.remote = suite.RemoteOf(t, i.e)

	suite.RunSteps(t, []suite.Step{
		{Name: "secret", Run: i.setSecret},
		{Name: "network", Run: i.network},
		{Name: "init", Run: i.initFromCluster},
		{Name: "topology", Run: i.sameTopology},
		{Name: "hardware", Run: i.sameHardware},
		{Name: "media", Run: i.mediaRefused},
		{Name: "status", Run: i.status},
	})
}

// setSecret gives the provider of secretNode the secret, through the node's IncusOS API.
func (i *intakeTest) setSecret(t *testing.T) {
	const at = "/1.0/system/provider"

	target := engine.ForEnv(i.e)

	observed, err := module.Observe(t.Context(), target, suite.Modules())
	if err != nil {
		t.Fatalf("observing the cluster: %v", err)
	}

	client, err := incusos.NodeClient(target.To(observed, secretNode), observed, secretNode)
	if err != nil {
		t.Fatal(err)
	}

	var provider osapi.SystemProvider

	err = client.Get(t.Context(), at, &provider)
	if err == nil {
		provider.Config.Config[secretKey] = secret
		err = client.Do(t.Context(), http.MethodPut, at, provider, nil)
	}

	if err != nil {
		t.Fatalf("setting %s on %s: %v", secretPath, secretNode, err)
	}
}

// network creates the physical network uplink as the code of a repository does, on each member and then for the cluster.
func (i *intakeTest) network(t *testing.T) {
	srv := suite.NodeClient(t, i.e, "node-1")

	create := func(srv incus.InstanceServer, config map[string]string) {
		err := srv.CreateNetwork(api.NetworksPost{Name: uplink, Type: "physical", NetworkPut: api.NetworkPut{Config: config}})
		if err != nil {
			t.Fatalf("creating the network %s: %v", uplink, err)
		}
	}

	for _, n := range i.e.Topology.Nodes {
		create(srv.UseTarget(n.Name), map[string]string{"parent": uplink})
	}

	create(srv, nil)
}

// initFromCluster creates virga/ from the cluster, and finds the secret named and nowhere written.
func (i *intakeTest) initFromCluster(t *testing.T) {
	before := suite.RunDirs(t)

	code, stdout, stderr := i.virga(t, "init", "--cluster", i.remote, "--virga", i.checkout)
	if code != 0 {
		t.Fatalf("virga init --cluster = %d, %q, want 0", code, stderr)
	}

	i.buildDir(t)

	file, err := os.ReadFile(filepath.Join(i.repo, "virga", "topology.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	requireNoSecret(t, map[string]string{"stdout": stdout, "stderr": stderr, "topology.yaml": string(file), "the run's log": suite.NewLog(t, before)})

	i.imported, err = topology.Parse(file)
	if err != nil {
		t.Fatalf("the topology that virga init wrote: %v\n%s", err, file)
	}

	leftOut := under(stdout, "these secret fields were left out of the topology")
	if !slices.Equal(leftOut, []string{secretNode + ": " + secretPath}) {
		t.Errorf("virga init names the left-out fields %q, want %s of %s alone", leftOut, secretPath, secretNode)
	}

	want := []string{"every node: " + outsideHardware}

	outside := under(stdout, "the topology has no place for this configuration of IncusOS")
	if !slices.Equal(outside, want) || strings.Contains(stdout, "physical network") {
		t.Errorf("virga init names %q outside hardware and printed %q, want %q and no line on a physical network", outside, stdout, want)
	}
}

// requireNoSecret stops the test if one of the texts, by what they are, has the secret, and prints none of them.
func requireNoSecret(t *testing.T, texts map[string]string) {
	t.Helper()

	for _, what := range slices.Sorted(maps.Keys(texts)) {
		if strings.Contains(texts[what], secret) {
			t.Errorf("%s has the value of %s", what, secretPath)
		}
	}

	if t.Failed() {
		t.FailNow()
	}
}

// sameTopology compares the nodes, the drives, the pools and the networks of the written topology with those that built the cluster.
func (i *intakeTest) sameTopology(t *testing.T) {
	built := *i.e.Topology
	built.Nodes = slices.Clone(built.Nodes)

	// What a virtual node has and its topology doesn't say.
	for j, n := range built.Nodes {
		built.Nodes[j].Address = i.e.NodeAddress(n.Name).Addr().String()
		built.Nodes[j].Drives = slices.Clone(n.Drives)

		for k, d := range n.Drives {
			built.Nodes[j].Drives[k].ID = filepath.Base(topology.VirtualDriveID(d))
		}
	}

	requireSame(t, "the topology", withoutDriveNames(t, &built), withoutDriveNames(t, i.imported))
}

// withoutDriveNames are the nodes, the pools and the networks of top, without the hardware and with each drive's id for its name.
func withoutDriveNames(t *testing.T, top *topology.Topology) any {
	t.Helper()

	settings, err := cluster.SettingsOf(top)
	if err != nil {
		t.Fatal(err)
	}

	ids := map[string]string{} // by the drive's name, which is the same drive on every virtual node
	nodes := slices.Clone(top.Nodes)

	for i, n := range nodes {
		nodes[i].Hardware = topology.Hardware{}
		nodes[i].Drives = slices.Clone(n.Drives)

		for j, d := range n.Drives {
			ids[d.Name] = d.ID
			nodes[i].Drives[j].Name = d.ID
		}
	}

	for _, p := range settings.Pools {
		for i, drive := range p.Drives {
			p.Drives[i] = ids[drive]
		}
	}

	return map[string]any{"nodes": nodes, "pools": settings.Pools, "networks": settings.Networks}
}

// sameHardware compares each node's hardware with the seeds that the engine wrote for the node.
func (i *intakeTest) sameHardware(t *testing.T) {
	for _, n := range i.imported.Nodes {
		if n.Hardware.Provider == nil {
			t.Fatalf("the hardware of %s has no provider", n.Name)
		}

		requireSame(t, "the hardware of "+n.Name, i.seeded(t, n.Name, i.mirrorOf(t, n)), n.Hardware)
	}
}

// mirrorOf is the URL of the mirror that n was installed from. The engine keeps its port nowhere, so the rest of the URL is what the test can check.
func (i *intakeTest) mirrorOf(t *testing.T, n topology.Node) string {
	t.Helper()

	mirror := n.Hardware.Provider.Config["server_url"]

	u, err := url.Parse(mirror)
	if err != nil || u.Port() == "" || mirror != "http://"+i.e.Gateway().String()+":"+u.Port()+"/os" {
		t.Fatalf("the provider of %s is at %q, %v, want the mirror at the gateway %s", n.Name, mirror, err, i.e.Gateway())
	}

	return mirror
}

// seeded is the engine's seeds of the node as an import has to write them. The engine seeds no service, and an import leaves out a service that has no value.
func (i *intakeTest) seeded(t *testing.T, node, mirror string) topology.Hardware {
	t.Helper()

	files, err := seed.Files(seed.Node{
		Name:              node,
		Domain:            i.e.Topology.Domain,
		Timezone:          i.e.Topology.Timezone,
		MAC:               i.e.MAC(node),
		Address:           i.e.NodeAddress(node),
		Gateway:           i.e.Gateway(),
		ClientCertificate: string(i.e.ClientCertificate),
		MirrorURL:         mirror,
		Applications:      append([]string{"incus"}, module.SeedsOf(suite.Modules(), i.e.Topology, node).Applications...),
	})
	if err != nil {
		t.Fatalf("the seeds of %s: %v", node, err)
	}

	h := topology.Hardware{
		Install:      &osseed.Install{},
		Network:      &osseed.Network{},
		Update:       &osseed.Update{},
		Provider:     &osseed.Provider{},
		Applications: &osseed.Applications{},
	}

	for file, s := range map[string]any{
		"install.yaml":      h.Install,
		"network.yaml":      h.Network,
		"update.yaml":       h.Update,
		"provider.yaml":     h.Provider,
		"applications.yaml": h.Applications,
	} {
		err := yaml.Unmarshal(files[file], s)
		if err != nil {
			t.Fatalf("the seed %s of %s: %v", file, node, err)
		}
	}

	// A node doesn't keep the version of a seed's format.
	h.Install.Version, h.Network.Version, h.Update.Version, h.Provider.Version, h.Applications.Version = "", "", "", "", ""

	// virga incusos media adds incus itself.
	h.Applications.Applications = slices.DeleteFunc(h.Applications.Applications, func(a osseed.Application) bool { return a.Name == "incus" })
	if len(h.Applications.Applications) == 0 {
		h.Applications = nil
	}

	if node == secretNode {
		h.Provider.Config[secretKey] = incusos.LeftOut
	}

	return h
}

func (i *intakeTest) mediaRefused(t *testing.T) {
	code, stdout, stderr := i.virga(t, "incusos", "media", secretNode)
	if code != 2 || !strings.Contains(stderr, "node "+secretNode+": hardware has 1 field that virga init left out, "+secretPath+".") {
		t.Fatalf("virga incusos media %s = %d, %q, %q, want 2 and the path of the field that was left out", secretNode, code, stdout, stderr)
	}
}

// status finds that the cluster is what the written topology describes, in every check but the one that a virtual node can't pass through a remote.
func (i *intakeTest) status(t *testing.T) {
	code, stdout, stderr := i.virga(t, "status", "--cluster", i.remote, "--format", "json")

	requireNoSecret(t, map[string]string{"stdout": stdout, "stderr": stderr})

	var status struct {
		Checks []struct {
			Name   string `json:"name"`
			Holds  bool   `json:"holds"`
			Reason string `json:"reason"`
		} `json:"checks"`
		Lines []module.Line `json:"lines"`
	}

	err := json.Unmarshal([]byte(stdout), &status)
	if code != 0 || err != nil {
		t.Fatalf("virga status --cluster = %d, %q, %v, want 0 and a document", code, stderr, err)
	}

	if len(status.Lines) != 0 {
		t.Errorf("virga status has the lines %+v, want none", status.Lines)
	}

	failed := map[string]string{} // the reason by the check
	passed := map[string]bool{}

	for _, c := range status.Checks {
		if c.Holds {
			passed[c.Name] = true
		} else {
			failed[c.Name] = c.Reason
		}
	}

	other := degradedReasons(failed["incusos.trusted"])
	other = slices.DeleteFunc(other, func(reason string) bool { return slices.Contains(virtualReasons, reason) })

	if passed["incusos.trusted"] || len(other) > 0 {
		t.Errorf("incusos.trusted holds %t and fails with %q, want it to fail with no reason but %q", passed["incusos.trusted"], other, virtualReasons)
	}

	delete(failed, "incusos.trusted")

	if len(failed) > 0 || !passed["cluster.described"] {
		t.Errorf("the checks that fail are %q and those that hold %v, want cluster.described and every other check but incusos.trusted to hold", failed, passed)
	}
}

// degradedReasons are the reasons in the failure of incusos.trusted, which names each node before the node's own.
func degradedReasons(failure string) []string {
	var reasons []string

	for part := range strings.SplitSeq(failure, ", ") {
		_, first, named := strings.Cut(part, "'s security state is degraded: ")
		if named {
			part = first
		}

		reasons = append(reasons, part)
	}

	return reasons
}

// under are the indented lines under the line of text that starts with heading, without their indent.
func under(text, heading string) []string {
	var (
		lines []string
		below bool
	)

	for line := range strings.Lines(text) {
		switch {
		case strings.HasPrefix(line, heading):
			below = true
		case below && strings.HasPrefix(line, "  "):
			lines = append(lines, strings.TrimSpace(line))
		default:
			below = false
		}
	}

	return lines
}

// requireSame fails the test with a diff of the two as YAML unless they are the same document.
func requireSame(t *testing.T, what string, built, imported any) {
	t.Helper()

	dir := t.TempDir()

	for name, v := range map[string]any{"built.yaml": built, "imported.yaml": imported} {
		data, err := yaml.Marshal(v)
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, name), data, 0o600)
		}

		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}

	cmd := exec.Command("git", "diff", "--no-index", "--no-ext-diff", "--no-color", "built.yaml", "imported.yaml")
	cmd.Dir = dir

	diff, err := cmd.CombinedOutput()
	if err != nil {
		t.Errorf("%s isn't what built the cluster, %v:\n%s", what, err, diff)
	}
}
