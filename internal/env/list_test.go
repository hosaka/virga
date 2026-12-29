package env

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/internal/substrate"
)

// listingHost is a host that lists the environments a and b, and answers a read of a's project with the status and text.
func listingHost(t *testing.T, status int, text string) *substrate.Host {
	t.Helper()

	owned := func(name string) api.Project {
		return api.Project{Name: name, ProjectPut: api.ProjectPut{Config: map[string]string{substrate.OwnedKey: "true"}}}
	}

	b := owned("virga-b")
	b.Config[keyRelease] = "202601010000"
	b.Config[keySubnet] = "10.171.1.0/24"

	node := fake.NewNode(t)
	node.Handle("/1.0/projects", []api.Project{owned("virga-a"), b})
	node.HandleFunc("/1.0/projects/virga-a", func(*http.Request) (int, any) { return status, text })
	node.Handle("/1.0/projects/virga-b", b)
	node.Handle("/1.0/instances", []api.Instance{})
	node.AsRemote(t, "projects")

	h, err := substrate.Connect()
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}

	return h
}

func TestListPassesOverAnEnvironmentThatIsGone(t *testing.T) {
	list, err := List(listingHost(t, http.StatusNotFound, "Project not found"))
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	if len(list) != 1 || list[0].Name != "b" || list[0].Release != "202601010000" || list[0].Subnet != "10.171.1.0/24" {
		t.Fatalf("List = %+v, want b alone with its release and subnet", list)
	}
}

func TestListReturnsAnotherFailure(t *testing.T) {
	_, err := List(listingHost(t, http.StatusInternalServerError, "the database is down"))
	if err == nil || !strings.Contains(err.Error(), "virga-a") {
		t.Fatalf("List = %v, want an error that names virga-a", err)
	}
}

// machinesHost is a host whose environments, by project, have the config and answer a list of their machines with it, "gone" for one that is deleted meanwhile.
func machinesHost(t *testing.T, configs map[string]map[string]string, machines map[string][]api.Instance) *substrate.Host {
	t.Helper()

	node := fake.NewNode(t)

	var projects []api.Project

	for name, config := range configs {
		project := api.Project{Name: name, ProjectPut: api.ProjectPut{Config: config}}
		project.Config[substrate.OwnedKey] = "true"
		projects = append(projects, project)
		node.Handle("/1.0/projects/"+name, project)
	}

	node.Handle("/1.0/projects", projects)
	node.HandleFunc("/1.0/instances", func(r *http.Request) (int, any) {
		listed, ok := machines[r.URL.Query().Get("project")]
		if !ok {
			return http.StatusNotFound, "Project not found"
		}

		return http.StatusOK, listed
	})
	node.AsRemote(t, "projects", "instances")

	h, err := substrate.Connect()
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}

	return h
}

func TestListReadsTheMachines(t *testing.T) {
	ten := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

	machine := func(name string, status api.StatusCode, created time.Time) api.Instance {
		return api.Instance{Name: name, Status: status.String(), StatusCode: status, CreatedAt: created}
	}

	h := machinesHost(t, map[string]map[string]string{
		"virga-empty":  {},
		"virga-gone":   {},
		"virga-lab":    {keyFrom: "/srv/lab", keyUse: `{"command":"go test TestX","test":true,"time":"2026-12-20T10:00:00Z"}`},
		"virga-schema": {keySchema: "99", keyTopology: "of: another schema", keyUse: "of another schema"},
	}, map[string][]api.Instance{
		"virga-empty":  {},
		"virga-lab":    {machine("node-1", api.Running, ten), machine("node-2", api.Stopped, ten.Add(-time.Hour))},
		"virga-schema": {machine("node-1", api.Running, ten)},
	})

	list, err := List(h)
	if err != nil || len(list) != 3 {
		t.Fatalf("List = %+v, %v, want empty, lab and schema, and gone passed over", list, err)
	}

	empty, lab, schema := list[0], list[1], list[2]

	if empty.Machines != 0 || empty.Running != 0 || empty.Created != nil || empty.From != "" {
		t.Errorf("empty = %+v, want no machine, no creation and no origin", empty)
	}

	if lab.Machines != 2 || lab.Running != 1 || lab.Created == nil || !lab.Created.Equal(ten.Add(-time.Hour)) || lab.From != "/srv/lab" {
		t.Errorf("lab = %+v, want 1 of 2 machines running, created with its oldest at 09:00, from /srv/lab", lab)
	}

	if lab.Use == nil || *lab.Use != (Use{Command: "go test TestX", Test: true, Time: ten}) || empty.Use != nil || schema.Use != nil {
		t.Errorf("the uses are %+v, %+v and %+v, want lab's alone", lab.Use, empty.Use, schema.Use)
	}

	if schema.Machines != 1 || schema.Running != 1 || schema.Nodes != 0 {
		t.Errorf("schema = %+v, want its machine running although its topology isn't read", schema)
	}
}
