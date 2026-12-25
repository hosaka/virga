package env

import (
	"net/http"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/substrate"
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
