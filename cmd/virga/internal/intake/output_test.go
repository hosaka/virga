package intake_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/cmd/virga/internal/intake"
	"hosaka.cc/virga/topology"
)

const releases = "the members run IncusOS 202612252003. release in the topology is empty, so a copy installs the newest release. Set it to pin a copy to one release"

// printed is what Print writes for a cluster home with the report.
func printed(t *testing.T, report intake.Report, code intake.Code) string {
	t.Helper()

	var out strings.Builder

	err := intake.Print(&out, "home-1", intake.Result{Topology: &topology.Topology{Name: "home"}, Report: report}, code)
	if err != nil {
		t.Fatal(err)
	}

	return out.String()
}

// requireFile holds got to the file under testdata.
func requireFile(t *testing.T, file, got string) {
	t.Helper()

	want, err := os.ReadFile(filepath.Join("testdata", file))
	if err != nil {
		t.Fatal(err)
	}

	if got != string(want) {
		t.Errorf("the output is\n%s\nwant %s\n%s", got, file, want)
	}
}

func TestPrintWritesEveryPart(t *testing.T) {
	report := intake.Report{
		Nodes: 3,
		LeftOut: map[string][]string{
			"node-2": {"provider.config.token"},
			"node-1": {"network.wireguard[0].private_key", "services.tailscale.auth_key"},
		},
		Pools: []string{"cache", "data", "remote"},
		LeftOutPools: []cluster.LeftOutPool{
			{Name: "local", Driver: "zfs"},
			{Name: "remote", Driver: "linstor"},
			{Name: "scratch", Driver: "dir", Sources: map[string]string{"node-1": "/a", "node-2": "/b", "node-3": ""}},
		},
		LINSTOR: []string{"a linstor section with the storage pool linstor doesn't describe the storage pool slow on node-1"},
		Quotas:  []string{"the volume cache in local on node-1 has a quota of 1GiB"},
		Release: releases,
		LeftOutNetworks: []cluster.LeftOutNetwork{
			{Name: "dmz", Status: "Created", Parents: map[string]string{"node-1": "vlan5", "node-2": "", "node-3": "vlan5"}},
			{Name: "uplink", Status: "Created", Parents: map[string]string{"node-1": "br0"}, Unread: map[string]string{"node-2": "timed out", "node-3": "timed out"}},
		},
		Outside: map[string][]string{
			"node-2": {"logging.syslog.address", "security.custom_ca_certs", "fallback_listener.listen_address"},
			"node-1": {"security.custom_ca_certs", "kernel.blacklist_modules", "fallback_listener.listen_address"},
			"node-3": {"security.custom_ca_certs", "kernel.blacklist_modules", "fallback_listener.listen_address"},
		},
	}

	code := intake.Code{Tracked: true, Roots: []intake.Root{
		{Path: ".", PoolFiles: []string{"modules/pool/main.tf"}},
		{Path: "modules/unused"},
		{
			Path:        "tofu/platform",
			ValueFiles:  []string{"placement.auto.tfvars", "terraform.tfvars"},
			Ignored:     []string{"secrets.auto.tfvars"},
			Providers:   []string{"hashicorp/random", "lxc/incus"},
			MemberNames: []string{"tofu/platform/main.tf:12", "tofu/platform/main.tf:30"},
			PoolFiles:   []string{"modules/pool/main.tf", "tofu/platform/storage.tf"},
			Unread:      []string{"shared", "tofu/platform/extra.tf.json"},
		},
	}}

	requireFile(t, "output-full.txt", printed(t, report, code))
}

func TestPrintLeavesEmptyPartsOut(t *testing.T) {
	report := intake.Report{Nodes: 1, Pools: []string{"data"}, Release: releases}

	requireFile(t, "output-plain.txt", printed(t, report, intake.Code{Tracked: true}))
}

// A pool on LINSTOR that no section names is left out, and one that the section names isn't.
func TestPrintNamesALeftOutPoolOnLINSTOR(t *testing.T) {
	report := intake.Report{Nodes: 3, LeftOutPools: []cluster.LeftOutPool{{Name: "remote", Driver: "linstor"}}, Release: releases}

	const want = "\nthe pool remote with the driver linstor isn't in the topology, because the topology has no linstor section\n"

	got := printed(t, report, intake.Code{Tracked: true})
	if !strings.Contains(got, want) {
		t.Errorf("the output is\n%s\nwant the line %q", got, want)
	}

	report.Pools = []string{"remote"}

	got = printed(t, report, intake.Code{Tracked: true})
	if strings.Contains(got, "isn't in the topology") {
		t.Errorf("the output is\n%s\nwant no pool left out", got)
	}
}

func TestPrintSaysWhyThereIsNoReportOnTheCode(t *testing.T) {
	report := intake.Report{Nodes: 3, Release: releases}

	for want, code := range map[string]intake.Code{
		"git tracks no file in this directory, so there is no report on its infrastructure code": {},
		"the files of this repository couldn't be listed, so there is no report on its infrastructure code: git ls-files: fatal: detected dubious ownership To add an exception, call: git config": {
			Unlisted: errors.New("git ls-files: fatal: detected dubious ownership\nTo add an exception, call:\n\n\tgit config"),
		},
	} {
		got := printed(t, report, code)
		if !strings.Contains(got, "\n\n"+want+"\n\n") {
			t.Errorf("the output is\n%s\nwant the line %q", got, want)
		}
	}
}

func TestPrintNamesAPathOfEveryNodeOnce(t *testing.T) {
	const heading = "\n\nthe topology has no place for this configuration of IncusOS, so a new node lacks it:\n"

	shared := []string{"security.custom_ca_certs", "fallback_listener.listen_address"}

	for _, tc := range []struct {
		what    string
		nodes   int
		outside map[string][]string
		want    string
	}{
		{"every node", 2, map[string][]string{"node-2": shared, "node-1": shared}, "  every node: security.custom_ca_certs\n  every node: fallback_listener.listen_address\n\n"},
		{"a node that has none", 3, map[string][]string{"node-2": shared[:1], "node-1": shared[:1]}, "  node-1: security.custom_ca_certs\n  node-2: security.custom_ca_certs\n\n"},
		{"one node", 1, map[string][]string{"node-1": shared}, "  node-1: security.custom_ca_certs\n  node-1: fallback_listener.listen_address\n\n"},
	} {
		got := printed(t, intake.Report{Nodes: tc.nodes, Release: releases, Outside: tc.outside}, intake.Code{Tracked: true})
		if !strings.Contains(got, heading+tc.want) {
			t.Errorf("%s: the output is\n%s\nwant the part\n%s", tc.what, got, tc.want)
		}
	}
}
