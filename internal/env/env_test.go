package env

import (
	"net/http"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/internal/seed"
	"hosaka.cc/virga/internal/substrate"
)

// labOn is a host with the environment lab of one node, the fake Incus that answers for it, and the config that its project is read with. A write changes nothing there.
func labOn(t *testing.T) (*substrate.Host, *fake.Node, map[string]string) {
	t.Helper()

	config := map[string]string{substrate.OwnedKey: "true", keySchema: Schema, keyTopology: "name: lab\nnodes: [{name: node-1}]\n", keySubnet: "10.171.1.0/24", keyHost: "{}"}

	node := fake.NewNode(t)
	node.HandleFunc("/1.0/projects/virga-lab", func(*http.Request) (int, any) {
		return http.StatusOK, api.Project{Name: "virga-lab", ProjectPut: api.ProjectPut{Config: config}}
	})
	node.AsRemote(t, "projects")

	h, err := substrate.Connect()
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}

	return h, node, config
}

func TestEnvKeepsTheInterface(t *testing.T) {
	h, node, config := labOn(t)

	e, err := Open(h, "lab")
	if err != nil || e.Interface != seed.DefaultInterface {
		t.Fatalf("Open without the key = %+v, %v, want the interface %s", e, err, seed.DefaultInterface)
	}

	err = e.SetInterface("lan")

	puts := node.Bodies("/1.0/projects/virga-lab")
	if err != nil || e.Interface != "lan" || len(puts) != 1 || !strings.Contains(puts[0], `"user.virga.interface":"lan"`) {
		t.Fatalf("SetInterface(lan) = %v with the interface %s and the PUTs %q, want lan stored", err, e.Interface, puts)
	}

	config[keyInterface] = "lan"

	e, err = Open(h, "lab")
	if err != nil || e.Interface != "lan" {
		t.Fatalf("Open with the key = %+v, %v, want the interface lan", e, err)
	}
}

func TestRestoredPutsBackTheInterface(t *testing.T) {
	h, node, config := labOn(t)
	config[keyInterface] = "br0"

	// A layer from before Virga recorded the name has none.
	for recorded, want := range map[string]string{"lan": "lan", "": seed.DefaultInterface} {
		e, err := Open(h, "lab")
		if err != nil {
			t.Fatalf("Open: %v", err)
		}

		before := len(node.Bodies("/1.0/projects/virga-lab"))
		err = e.Restored(LayerRef{Name: "installed", Key: "0123456789abcdef"}, nil, "202612151427", recorded, nil)

		puts := node.Bodies("/1.0/projects/virga-lab")[before:]
		if err != nil || e.Interface != want || len(puts) != 1 || !strings.Contains(puts[0], `"user.virga.interface":"`+want+`"`) {
			t.Errorf("Restored with the interface %q = %v with the interface %s and the PUTs %q, want %s stored at once with the rest", recorded, err, e.Interface, puts, want)
		}
	}
}
