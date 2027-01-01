package linstor_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/module"
)

func TestAnObservationReadsASizePastASilentContainer(t *testing.T) {
	saved := module.DialTimeout

	t.Cleanup(func() { module.DialTimeout = saved })

	module.DialTimeout = time.Second

	nodes := threeNodes(t)
	config := map[string]string{connectionKey: serveController(t, recorded(t, "app")).URL}
	target := newTarget(t)
	target.Addresses = map[string]string{}

	var members []api.ClusterMember

	for i, n := range nodes {
		name := fmt.Sprintf("node-%d", i+1)
		target.Addresses[name] = n.Addr()
		members = append(members, api.ClusterMember{ServerName: name, URL: n.URL(), Status: "Online"})

		n.Handle("/1.0", server(name, config))
	}

	instances := []api.Instance{
		{Project: "default", Name: "a-silent", Type: "container", Location: "node-1", Status: "Running"},
		{Project: "default", Name: "b-app", Type: "container", Location: "node-1", Status: "Running"},
	}

	for _, n := range nodes {
		n.Handle("/1.0/cluster/members", members)
		n.Handle("/1.0/instances", instances)
		n.Handle("/1.0/certificates", []api.Certificate{})
		n.Handle("/1.0/storage-pools", []api.StoragePool{})
	}

	ended := make(chan struct{})
	t.Cleanup(func() { close(ended) })

	for _, n := range nodes {
		n.HandleFunc("/1.0/instances/a-silent/sftp", func(*http.Request) (int, any) {
			<-ended

			return http.StatusInternalServerError, "gone"
		})
		n.Files("default", "b-app", map[string]string{imageSize: "20971520\n", appSize: "20971520\n"})
	}

	began := time.Now()

	c, err := module.Observe(t.Context(), target, []module.Module{incusos.Module{}, cluster.Module{}, linstor.Module{}})
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	took := time.Since(began)
	if took < 2*time.Second {
		t.Errorf("the observation took %s, want the two seconds a silent container has", took)
	}

	// All of one observation's connections go to the member that answered.
	var got []string
	for _, n := range nodes {
		got = append(got, slices.DeleteFunc(n.Requests(), func(r string) bool { return !strings.Contains(r, "/sftp") })...)
	}

	if !slices.Equal(got, []string{sftpOf("a-silent"), sftpOf("b-app")}) {
		t.Errorf("the members had the connections %v, want a-silent's and then b-app's", got)
	}

	requireDevices(t, linstor.From(c), appResource, map[string]int64{"node-1": 10485760}, map[string]string{"node-2": noContainer, "node-3": noContainer})
}
