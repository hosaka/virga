package intake_test

import (
	"context"
	"reflect"
	"strings"
	"testing"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	osseed "github.com/lxc/incus-os/incus-osd/api/seed"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/cmd/virga/internal/intake"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/topology"
)

const (
	head      = "# The cluster, as a test writes it.\n"
	createdBy = `# created_by: code    # remove the first "#" if the code of this repository creates this pool`
	leftOut   = "left-out-by-virga-init # virga init left this secret out. Put the value in, or remove the field"
	newKey    = ". Without the field IncusOS makes a new key, which the peers don't know"
)

// marked is a node with a secret left out in each kind of place: in a list, in a list of a list, in a map whose key has dots, and in a map of texts.
func marked(ctx context.Context, node string, skip []string) (incusos.Hardware, error) {
	h, err := plain(ctx, node, skip)
	if node != "node-1" {
		return h, err
	}

	h.Seeds.Network.Proxy = &osapi.SystemNetworkProxy{Servers: map[string]osapi.SystemNetworkProxyServer{
		"open.test":  {Host: "open.test:3128"},
		"proxy.test": {Host: "proxy.test:3128", Username: "virga", Password: incusos.LeftOut},
	}}
	h.Seeds.Network.Wireguard = []osapi.SystemNetworkWireguard{
		{Name: "wg0", Port: 51820},
		{Name: "wg1", PrivateKey: incusos.LeftOut, Peers: []osapi.SystemNetworkWireguardPeer{{PublicKey: "public-1"}, {PublicKey: "public-2", PresharedKey: incusos.LeftOut}}},
	}

	h.Seeds.Provider = &osseed.Provider{SystemProviderConfig: osapi.SystemProviderConfig{Name: "images", Config: map[string]string{
		"server_url":         "https://images.test",
		"server_certificate": "-----BEGIN CERTIFICATE-----\npublic\n-----END CERTIFICATE-----\n",
		"token":              incusos.LeftOut,
		"new.key":            incusos.LeftOut,
	}}}
	h.Seeds.Services = &osseed.Services{Tailscale: &osapi.ServiceTailscaleConfig{AuthKey: incusos.LeftOut}, ISCSI: &osapi.ServiceISCSIConfig{Targets: []osapi.ServiceISCSITarget{}}}
	h.Seeds.Applications = &osseed.Applications{Applications: []osseed.Application{}}
	h.LeftOut = incusos.LeftOutIn(h.Seeds)

	return h, err
}

// written is a cluster with LINSTOR and secrets, as a result and as its file.
func written(t *testing.T) (intake.Result, string) {
	t.Helper()

	r, err := intake.Build(t.Context(), "lab", withLINSTOR(t), marked)
	if err != nil {
		t.Fatal(err)
	}

	data, err := intake.YAML(r, head)
	if err != nil {
		t.Fatal(err)
	}

	return r, string(data)
}

func TestYAMLReadsBack(t *testing.T) {
	r, file := written(t)
	if !strings.HasPrefix(file, head+"name: lab\n") {
		t.Errorf("the file doesn't start with the comment and the name:\n%s", file)
	}

	if strings.Contains(file, "virtual:") {
		t.Errorf("the file has the sizes of virtual machines, want the defaults to hold:\n%s", file)
	}

	got, err := topology.Parse([]byte(file))
	if err != nil {
		t.Fatalf("%v, of\n%s", err, file)
	}

	if !reflect.DeepEqual(got, r.Topology) {
		t.Errorf("the file reads back as\n%+v\nwant\n%+v", got, r.Topology)
	}
}

func TestYAMLMarksTheSecrets(t *testing.T) {
	r, file := written(t)

	for _, want := range []string{
		"private_key: " + leftOut + newKey + "\n",
		"preshared_key: " + leftOut + "\n",
		"password: " + leftOut + "\n",
		"token: " + leftOut + "\n",
		"new.key: " + leftOut + "\n",
		"auth_key: " + leftOut + "\n",
	} {
		if strings.Count(file, " "+want) != 1 {
			t.Errorf("the file doesn't have one line that ends in %q:\n%s", want, file)
		}
	}

	paths := r.Report.LeftOut["node-1"]
	if len(paths) != 6 || strings.Count(file, incusos.LeftOut) != 6 {
		t.Errorf("the report names %q, want the six marks of the file:\n%s", paths, file)
	}
}

func TestYAMLHasThePoolsInOrder(t *testing.T) {
	_, file := written(t)

	want := `modules:
    cluster:
        pools:
            - name: data
              driver: zfs
              drives:
                - data
             ` + createdBy + `
    linstor:
        pool: remote
        drives:
            - linstor
       ` + createdBy + `
`
	if !strings.HasSuffix(file, want) {
		t.Errorf("the file doesn't end with\n%s\nit is\n%s", want, file)
	}
}

// The comment says to remove its first #, and nothing else. So the rest of the line must be a key of the pool then.
func TestYAMLTakesCreatedByWithoutTheHash(t *testing.T) {
	_, file := written(t)

	if strings.Count(file, createdBy) != 2 {
		t.Fatalf("the file doesn't have the comment on created_by twice:\n%s", file)
	}

	file = strings.ReplaceAll(file, createdBy, strings.TrimPrefix(createdBy, "#"))

	top, err := topology.Parse([]byte(file))
	if err != nil {
		t.Fatalf("%v, of\n%s", err, file)
	}

	local, err := cluster.SettingsOf(top)
	if err != nil || len(local.Pools) != 1 || local.Pools[0].CreatedBy != cluster.CreatedByCode {
		t.Errorf("the cluster section is %+v, %v, want the pool created by the code", local, err)
	}

	remote, err := linstor.SettingsOf(top)
	if err != nil || remote == nil || remote.CreatedBy != linstor.CreatedByCode {
		t.Errorf("the linstor section is %+v, %v, want the pool created by the code", remote, err)
	}
}
