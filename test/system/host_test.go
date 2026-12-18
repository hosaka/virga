//go:build system

package system

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/substrate"
)

func TestPoolIsBtrfs(t *testing.T) {
	h := host(t)

	name, _, err := h.EnsurePool(os.Getenv("VIRGA_POOL"))
	if err != nil {
		t.Fatalf("EnsurePool: %v", err)
	}

	again, created, err := h.EnsurePool(os.Getenv("VIRGA_POOL"))
	if err != nil || created || again != name {
		t.Fatalf("EnsurePool again = %s, created %v, %v", again, created, err)
	}
}

func TestProjectAndBridge(t *testing.T) {
	h := host(t)
	n := name(t)
	project := "virga-" + n
	bridge := "vg-" + strings.TrimPrefix(n, "sys-")

	subnet, err := h.FreeSubnet()
	if err != nil {
		t.Fatalf("FreeSubnet: %v", err)
	}

	p, err := h.CreateProject(project, map[string]string{"user.virga.id": "abc"})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	keys, err := p.Keys()
	if err != nil || keys["user.virga.id"] != "abc" || keys[substrate.OwnedKey] != "true" {
		t.Fatalf("Keys() = %v, %v", keys, err)
	}

	err = p.CreateBridge(bridgeIn(bridge, subnet))
	if err != nil {
		t.Fatalf("CreateBridge: %v", err)
	}

	next, err := h.FreeSubnet()
	if err != nil || next == subnet {
		t.Fatalf("FreeSubnet with the bridge up = %s, %v, want another than %s", next, err, subnet)
	}

	err = h.DeleteProject(project)
	if err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}

	_, err = h.OpenProject(project)
	if err == nil {
		t.Fatalf("OpenProject succeeded on a deleted project")
	}

	_, _, err = raw(t).GetNetwork(bridge)
	if !api.StatusErrorCheck(err, http.StatusNotFound) {
		t.Fatalf("the bridge %s is still there: %v", bridge, err)
	}

	err = h.DeleteProject(project)
	if err != nil {
		t.Fatalf("DeleteProject again: %v", err)
	}
}

func TestUnmarkedProjectIsNotTouched(t *testing.T) {
	h := host(t)
	r := raw(t)
	project := "virga-" + name(t)

	err := r.CreateProject(api.ProjectsPost{Name: project})
	if err != nil {
		t.Fatalf("raw CreateProject: %v", err)
	}

	t.Cleanup(func() { _ = r.DeleteProject(project) })

	_, err = h.OpenProject(project)
	if err == nil || !strings.Contains(err.Error(), project) {
		t.Fatalf("OpenProject = %v, want an error naming %s", err, project)
	}

	err = h.DeleteProject(project)
	if err == nil || !strings.Contains(err.Error(), project) {
		t.Fatalf("DeleteProject = %v, want an error naming %s", err, project)
	}

	_, _, err = r.GetProject(project)
	if err != nil {
		t.Fatalf("the unmarked project is gone: %v", err)
	}
}
