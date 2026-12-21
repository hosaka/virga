package runtime_test

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/runtime"
)

// server is what a node's own Incus answers on GET /1.0, clustered or not.
func server(clustered bool) api.Server {
	s := api.Server{}
	s.Environment.ServerClustered = clustered

	return s
}

// nodesAt is an environment's target with node-1, node-2 and on at the addresses.
func nodesAt(t *testing.T, addresses ...string) *module.Target {
	t.Helper()

	cert, key := fake.ClientCertificate(t)
	target := &module.Target{Name: "lab", Virtual: true, Addresses: map[string]string{}, ClientCertificate: cert, ClientKey: key, Insecure: true}

	for i, address := range addresses {
		target.Addresses[fmt.Sprintf("node-%d", i+1)] = address
	}

	return target
}

func TestFormed(t *testing.T) {
	runtime.SetInterval(t, 10*time.Millisecond)

	unclustered := fake.NewCluster(t, 2)
	for _, n := range unclustered {
		n.Handle("/1.0", server(false))
	}

	formed, err := runtime.Formed(t.Context(), nodesAt(t, unclustered[0].Addr(), unclustered[1].Addr()), time.Minute)
	if formed || err != nil {
		t.Errorf("Formed(two nodes unclustered) = %v, %v, want false", formed, err)
	}

	alone := fake.NewNode(t)
	alone.Handle("/1.0", server(false))

	formed, err = runtime.Formed(t.Context(), nodesAt(t, alone.Addr(), fake.Stalled(t)), time.Second)
	if formed || !errors.Is(err, runtime.ErrTimeout) || !slices.Contains(alone.Requests(), "GET /1.0") {
		t.Errorf("Formed(one node unclustered, one stalled) = %v, %v after the requests %v, want ErrTimeout after one or more", formed, err, alone.Requests())
	}

	up, down := fake.NewNode(t), fake.NewNode(t)
	up.Handle("/1.0", server(true))
	down.Stop()

	formed, err = runtime.Formed(t.Context(), nodesAt(t, up.Addr(), down.Addr()), time.Minute)
	if !formed || err != nil {
		t.Errorf("Formed(one node clustered, one stopped) = %v, %v, want true", formed, err)
	}

	var tries atomic.Int32

	late, stopped := fake.NewNode(t), fake.NewNode(t)
	late.HandleFunc("/1.0", func(*http.Request) (int, any) {
		if tries.Add(1) == 1 {
			return http.StatusServiceUnavailable, "starting up"
		}

		return http.StatusOK, server(true)
	})
	stopped.Stop()

	formed, err = runtime.Formed(t.Context(), nodesAt(t, late.Addr(), stopped.Addr()), time.Minute)
	if !formed || err != nil || tries.Load() != 2 {
		t.Errorf("Formed(a node that answers clustered at its second try) = %v, %v after %d tries, want true after 2", formed, err, tries.Load())
	}
}
