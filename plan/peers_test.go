package plan_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
)

func TestPeersWait(t *testing.T) {
	clustered := api.Server{}
	clustered.APIExtensions = []string{"clustering"}
	clustered.Environment.ServerClustered = true

	nodes := fake.NewCluster(t, 2)
	for _, n := range nodes {
		n.Handle("/1.0/cluster/members", []api.ClusterMember{{ServerName: "node-1"}, {ServerName: "node-2"}})
		n.HandleFunc("/1.0", func(r *http.Request) (int, any) {
			if r.URL.Query().Get("target") == "node-1" {
				return http.StatusInternalServerError, "Target cluster member is unavailable"
			}

			return http.StatusOK, clustered
		})
	}

	cert, key := fake.ClientCertificate(t)
	a := &plan.Action{Target: &module.Target{
		Name:              "lab",
		Addresses:         map[string]string{"node-1": nodes[0].Addr(), "node-2": nodes[1].Addr()},
		ClientCertificate: cert,
		ClientKey:         key,
		Insecure:          true,
	}}

	p := plan.New(nil)
	p.Wait(plan.PeersWait())

	err := p.Validate()
	if err != nil {
		t.Errorf("Validate() of a plan with PeersWait() = %v, want nil", err)
	}

	err = plan.PeersWait().Probe(t.Context(), a)
	if err == nil || !strings.Contains(err.Error(), "node-2 to node-1") {
		t.Errorf("the probe of PeersWait() with node-2 refusing node-1 = %v, want an error naming both", err)
	}

	err = plan.PeersWait("node-1").Probe(t.Context(), a)
	if err != nil {
		t.Errorf("the probe of PeersWait(node-1 left out) with node-2 refusing node-1 = %v, want nil", err)
	}
}
