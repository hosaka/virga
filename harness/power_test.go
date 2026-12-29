package harness

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/internal/substrate"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

func TestPowerCycleFailsWithEitherHalf(t *testing.T) {
	cases := []struct {
		machine api.StatusCode // node-1's before the cycle
		refused string         // the change of it that the host refuses, and the only one it is asked for
	}{
		{api.Running, "stop"},
		{api.Stopped, "start"},
	}

	for _, tc := range cases {
		t.Run(tc.refused, func(t *testing.T) {
			var asked []string

			host := fake.NewNode(t)
			host.Handle("/1.0", api.Server{ServerUntrusted: api.ServerUntrusted{APIExtensions: []string{"projects", "instances"}, Auth: "trusted"}})
			host.Handle("/1.0/projects/virga-lab", api.Project{Name: "virga-lab", ProjectPut: api.ProjectPut{Config: api.ConfigMap{substrate.OwnedKey: "true"}}})
			host.HandleFunc("/1.0/instances/node-1/state", func(r *http.Request) (int, any) {
				if r.Method != http.MethodPut {
					return http.StatusOK, api.InstanceState{Status: tc.machine.String(), StatusCode: tc.machine}
				}

				var put api.InstanceStatePut

				_ = json.NewDecoder(r.Body).Decode(&put)
				asked = append(asked, put.Action)

				return http.StatusInternalServerError, "no " + put.Action
			})

			cert, key := fake.ClientCertificate(t)
			top := topology.Reference()
			top.Nodes = top.Nodes[:1]

			e := &env.Env{Name: "lab", Topology: top, Project: projectOn(t, host, cert, key)}
			f := &fakeTB{TB: t}
			out := &output{w: t.Output()}

			r, err := engine.Start(engine.Options{StateDir: t.TempDir(), Out: out, Target: &module.Target{Name: "lab", Virtual: true, Addresses: map[string]string{}, ClientCertificate: cert, ClientKey: key}})
			if err != nil {
				t.Fatalf("Start: %v", err)
			}

			t.Cleanup(func() { _ = r.Close() })

			done := make(chan struct{})

			// Fatal ends the goroutine it is called on.
			go func() {
				defer close(done)
				(&Cluster{env: e, run: r, out: out}).PowerCycle(f)
			}()

			<-done

			failure := strings.Join(f.failed, "\n")
			if !strings.Contains(failure, "no "+tc.refused) || !strings.Contains(failure, "\nlog: ") || !slices.Equal(slices.Compact(asked), []string{tc.refused}) {
				t.Errorf("PowerCycle failed with %q after the host was asked to %q, want its refusal of the %s alone, with the run's log", failure, asked, tc.refused)
			}
		})
	}
}
