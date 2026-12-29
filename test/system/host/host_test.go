//go:build system

package host

import (
	"net/http"
	"net/netip"
	"os"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/substrate"
	"hosaka.cc/virga/test/suite"
)

func TestHostPoolIsBtrfs(t *testing.T) {
	h := suite.Host(t)

	name, _, err := h.EnsurePool(os.Getenv("VIRGA_POOL"))
	if err != nil {
		t.Fatalf("EnsurePool: %v", err)
	}

	again, created, err := h.EnsurePool(os.Getenv("VIRGA_POOL"))
	if err != nil || created || again != name {
		t.Fatalf("EnsurePool again = %s, created %v, %v", again, created, err)
	}
}

func TestHostProjectAndBridge(t *testing.T) {
	h := suite.Host(t)
	n := suite.Name(t)
	project := "virga-" + n
	bridge := "vg-" + strings.TrimPrefix(n, "sys-")

	p, err := h.CreateProject(project, map[string]string{"user.virga.id": "abc"})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	keys, err := p.Keys()
	if err != nil || keys["user.virga.id"] != "abc" || keys[substrate.OwnedKey] != "true" {
		t.Fatalf("Keys() = %v, %v", keys, err)
	}

	var subnet netip.Prefix

	err = h.ClaimSubnet(func(free netip.Prefix) error {
		subnet = free

		return p.CreateBridge(suite.BridgeIn(bridge, subnet))
	})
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

	_, _, err = suite.Raw(t).GetNetwork(bridge)
	if !api.StatusErrorCheck(err, http.StatusNotFound) {
		t.Fatalf("the bridge %s is still there: %v", bridge, err)
	}

	err = h.DeleteProject(project)
	if err != nil {
		t.Fatalf("DeleteProject again: %v", err)
	}
}

func TestHostUnmarkedProjectIsNotTouched(t *testing.T) {
	h := suite.Host(t)
	r := suite.Raw(t)
	project := "virga-" + suite.Name(t)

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

func TestHostDeleteProjectLeavesOtherProjects(t *testing.T) {
	h := suite.Host(t)
	r := suite.Raw(t)
	n := suite.Name(t)
	project := "virga-" + n
	keep := n + "-keep"

	pool, _, err := h.EnsurePool(os.Getenv("VIRGA_POOL"))
	if err != nil {
		t.Fatalf("EnsurePool: %v", err)
	}

	err = r.CreateStoragePoolVolume(pool, api.StorageVolumesPost{Name: keep, Type: "custom"})
	if err != nil {
		t.Fatalf("raw CreateStoragePoolVolume: %v", err)
	}

	t.Cleanup(func() { _ = r.DeleteStoragePoolVolume(pool, "custom", keep) })

	err = r.CreateProfile(api.ProfilesPost{Name: keep})
	if err != nil {
		t.Fatalf("raw CreateProfile: %v", err)
	}

	t.Cleanup(func() { _ = r.DeleteProfile(keep) })

	// Without its own volumes and profiles, the project's calls for them reach the default project's.
	err = r.CreateProject(api.ProjectsPost{
		Name: project,
		ProjectPut: api.ProjectPut{Config: map[string]string{
			substrate.OwnedKey:         "true",
			"features.storage.volumes": "false",
			"features.profiles":        "false",
		}},
	})
	if err != nil {
		t.Fatalf("raw CreateProject: %v", err)
	}

	err = h.DeleteProject(project)
	if err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}

	_, _, err = r.GetStoragePoolVolume(pool, "custom", keep)
	if err != nil {
		t.Fatalf("the default project's volume %s is gone: %v", keep, err)
	}

	_, _, err = r.GetProfile(keep)
	if err != nil {
		t.Fatalf("the default project's profile %s is gone: %v", keep, err)
	}
}
