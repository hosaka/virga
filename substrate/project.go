package substrate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/netip"
	"strings"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"
)

const (
	keyPrefix = "user.virga."

	// projectKey names the project a bridge belongs to.
	projectKey = "user.virga.project"
)

// ErrProjectExists means the host has a project of that name already.
var ErrProjectExists = errors.New("the project exists already")

// Project is a project Virga made, and what it holds.
type Project struct {
	host   *Host
	name   string
	server incus.InstanceServer
}

// Bridge is an environment's test LAN.
type Bridge struct {
	Name string

	// Gateway is the bridge's address with its prefix, 10.171.0.1/24.
	Gateway netip.Prefix

	DHCPFrom netip.Addr
	DHCPTo   netip.Addr
}

// CreateProject creates a marked project with the given keys, refused with ErrProjectExists when the host has one of its name.
func (h *Host) CreateProject(name string, keys map[string]string) (*Project, error) {
	return h.createProject(name, "A Virga environment", keys)
}

// createProject is CreateProject with a description.
func (h *Host) createProject(name, description string, keys map[string]string) (*Project, error) {
	config := map[string]string{
		"features.profiles":        "true",
		"features.storage.volumes": "true",
		"features.networks":        "false",
	}

	maps.Copy(config, keys)
	config[OwnedKey] = "true"

	err := h.server.CreateProject(api.ProjectsPost{
		Name:       name,
		ProjectPut: api.ProjectPut{Config: config, Description: description},
	})
	if api.StatusErrorCheck(err, http.StatusConflict) {
		return nil, fmt.Errorf("creating project %s: %w", name, ErrProjectExists)
	}

	if err != nil {
		return nil, fmt.Errorf("creating project %s: %w", name, err)
	}

	return h.project(name), nil
}

// OpenProject opens a project Virga made.
func (h *Host) OpenProject(name string) (*Project, error) {
	project, _, err := h.server.GetProject(name)
	if err != nil {
		return nil, fmt.Errorf("project %s: %w", name, err)
	}

	if project.Config[OwnedKey] != "true" {
		return nil, notOwned(name)
	}

	return h.project(name), nil
}

// Projects are the projects that carry Virga's mark.
func (h *Host) Projects() ([]*Project, error) {
	projects, err := h.server.GetProjects()
	if err != nil {
		return nil, fmt.Errorf("projects: %w", err)
	}

	var owned []*Project

	for _, project := range projects {
		if project.Config[OwnedKey] == "true" {
			owned = append(owned, h.project(project.Name))
		}
	}

	return owned, nil
}

// DeleteProject deletes a project Virga made with everything in it and its bridges. A missing project is fine.
func (h *Host) DeleteProject(name string) error {
	return h.deleteProject(context.Background(), name)
}

// deleteProject is DeleteProject, ended by ctx.
func (h *Host) deleteProject(ctx context.Context, name string) error {
	h = h.within(ctx)

	project, _, err := h.server.GetProject(name)
	if api.StatusErrorCheck(err, http.StatusNotFound) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("project %s: %w", name, err)
	}

	if project.Config[OwnedKey] != "true" {
		return notOwned(name)
	}

	p := h.project(name)

	err = p.deleteInstances(ctx)
	if err != nil {
		return err
	}

	err = p.deleteVolumes()
	if err != nil {
		return err
	}

	err = p.deleteBridges()
	if err != nil {
		return err
	}

	err = p.deleteProfiles()
	if err != nil {
		return err
	}

	err = h.server.DeleteProject(name)
	if err != nil {
		return fmt.Errorf("deleting project %s: %w", name, err)
	}

	return nil
}

func (h *Host) project(name string) *Project {
	return &Project{host: h, name: name, server: h.server.UseProject(name)}
}

func notOwned(project string) error {
	return fmt.Errorf("project %s lacks %s, so Virga didn't make it and won't touch it", project, OwnedKey)
}

// Name is the project's name.
func (p *Project) Name() string {
	return p.name
}

// Keys are the project's user.virga.* keys.
func (p *Project) Keys() (map[string]string, error) {
	project, _, err := p.host.server.GetProject(p.name)
	if err != nil {
		return nil, fmt.Errorf("project %s: %w", p.name, err)
	}

	keys := map[string]string{}

	for k, v := range project.Config {
		if strings.HasPrefix(k, keyPrefix) {
			keys[k] = v
		}
	}

	return keys, nil
}

// MachineSummary is what a project's list says of a machine.
type MachineSummary struct {
	Name    string
	Running bool // it isn't stopped, so it takes its memory
	Created time.Time
}

// Machines are the project's machines, read in one request.
func (p *Project) Machines() ([]MachineSummary, error) {
	instances, err := p.server.GetInstances(api.InstanceTypeAny)
	if err != nil {
		return nil, fmt.Errorf("project %s: %w", p.name, err)
	}

	machines := make([]MachineSummary, 0, len(instances))
	for _, i := range instances {
		machines = append(machines, MachineSummary{Name: i.Name, Running: i.StatusCode != api.Stopped, Created: i.CreatedAt})
	}

	return machines, nil
}

// SetKeys sets keys on the project and leaves its other keys as they are.
func (p *Project) SetKeys(keys map[string]string) error {
	project, etag, err := p.host.server.GetProject(p.name)
	if err != nil {
		return fmt.Errorf("project %s: %w", p.name, err)
	}

	put := project.Writable()
	maps.Copy(put.Config, keys)

	err = p.host.server.UpdateProject(p.name, put, etag)
	if err != nil {
		return fmt.Errorf("project %s: %w", p.name, err)
	}

	return nil
}

// CreateProfile creates a profile in the project. It is false when the project already has one of that name.
func (p *Project) CreateProfile(name string, config map[string]string) (bool, error) {
	var err error

	// Incus reports a profile that exists as a plain error, so a failed create reads it, and one deleted since gets a second create.
	for range 2 {
		err = p.server.CreateProfile(api.ProfilesPost{Name: name, ProfilePut: api.ProfilePut{Config: config}})
		if err == nil {
			return true, nil
		}

		_, found, readErr := p.ProfileConfig(name)
		if readErr != nil {
			return false, errors.Join(fmt.Errorf("creating profile %s: %w", name, err), readErr)
		}

		if found {
			return false, nil
		}
	}

	return false, fmt.Errorf("creating profile %s: %w", name, err)
}

// ProfileConfig is a profile's config, not found when the project lacks the profile.
func (p *Project) ProfileConfig(name string) (map[string]string, bool, error) {
	profile, _, err := p.server.GetProfile(name)
	if api.StatusErrorCheck(err, http.StatusNotFound) {
		return nil, false, nil
	}

	if err != nil {
		return nil, false, fmt.Errorf("profile %s: %w", name, err)
	}

	return profile.Config, true, nil
}

// DeleteProfile deletes a profile of the project. A missing profile is fine.
func (p *Project) DeleteProfile(name string) error {
	err := p.server.DeleteProfile(name)
	if err != nil && !api.StatusErrorCheck(err, http.StatusNotFound) {
		return fmt.Errorf("deleting profile %s: %w", name, err)
	}

	return nil
}

// CreateBridge creates the project's bridge in the default project, marked with the project's name.
func (p *Project) CreateBridge(b Bridge) error {
	err := p.host.server.CreateNetwork(api.NetworksPost{
		Name: b.Name,
		Type: "bridge",
		NetworkPut: api.NetworkPut{
			Config: map[string]string{
				"ipv4.address":     b.Gateway.String(),
				"ipv4.nat":         "true",
				"ipv4.dhcp.ranges": b.DHCPFrom.String() + "-" + b.DHCPTo.String(),
				"ipv6.address":     "none",
				"bridge.mtu":       "9000",
				OwnedKey:           "true",
				projectKey:         p.name,
			},
			Description: "The test LAN of " + p.name,
		},
	})
	if err != nil {
		return fmt.Errorf("creating bridge %s: %w", b.Name, err)
	}

	return nil
}

// ImportISO imports an ISO image as a custom volume of the project.
func (p *Project) ImportISO(pool, volume string, r io.Reader) error {
	op, err := p.server.CreateStoragePoolVolumeFromISO(pool, incus.StorageVolumeBackupArgs{BackupFile: r, Name: volume})
	if err == nil {
		err = op.Wait()
	}

	if err != nil {
		return fmt.Errorf("importing %s into pool %s: %w", volume, pool, err)
	}

	return nil
}

// HasVolume tells whether the project has a custom volume on the pool.
func (p *Project) HasVolume(pool, volume string) (bool, error) {
	_, _, err := p.server.GetStoragePoolVolume(pool, "custom", volume)
	if api.StatusErrorCheck(err, http.StatusNotFound) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("volume %s on pool %s: %w", volume, pool, err)
	}

	return true, nil
}

// DeleteVolume deletes a custom volume of the project. A missing volume is fine.
func (p *Project) DeleteVolume(pool, volume string) error {
	err := p.server.DeleteStoragePoolVolume(pool, "custom", volume)
	if err != nil && !api.StatusErrorCheck(err, http.StatusNotFound) {
		return fmt.Errorf("deleting volume %s on pool %s: %w", volume, pool, err)
	}

	return nil
}

func (p *Project) deleteInstances(ctx context.Context) error {
	names, err := p.server.GetInstanceNames(api.InstanceTypeAny)
	if err != nil {
		return fmt.Errorf("project %s: %w", p.name, err)
	}

	for _, name := range names {
		err := p.stop(ctx, name, true, 0)
		if err != nil {
			return err
		}

		op, err := p.server.DeleteInstance(name)
		if err == nil {
			err = op.WaitContext(ctx)
		}

		if err != nil {
			return fmt.Errorf("deleting instance %s: %w", name, err)
		}
	}

	return nil
}

func (p *Project) deleteVolumes() error {
	pools, err := p.server.GetStoragePoolNames()
	if err != nil {
		return err
	}

	for _, pool := range pools {
		volumes, err := p.server.GetStoragePoolVolumes(pool)
		if err != nil {
			return fmt.Errorf("volumes on pool %s: %w", pool, err)
		}

		for _, v := range volumes {
			// A project without its own volumes is shown the default project's.
			if v.Type != "custom" || v.Project != p.name {
				continue
			}

			err := p.DeleteVolume(pool, v.Name)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

func (p *Project) deleteBridges() error {
	networks, err := p.host.server.GetNetworks()
	if err != nil {
		return err
	}

	for _, n := range networks {
		if n.Config[OwnedKey] != "true" || n.Config[projectKey] != p.name {
			continue
		}

		err := p.host.server.DeleteNetwork(n.Name)
		if err != nil {
			return fmt.Errorf("deleting bridge %s: %w", n.Name, err)
		}
	}

	return nil
}

func (p *Project) deleteProfiles() error {
	profiles, err := p.server.GetProfiles()
	if err != nil {
		return fmt.Errorf("profiles of project %s: %w", p.name, err)
	}

	for _, profile := range profiles {
		// A project without its own profiles is shown the default project's.
		if profile.Name == "default" || profile.Project != p.name {
			continue
		}

		err := p.DeleteProfile(profile.Name)
		if err != nil {
			return err
		}
	}

	return nil
}

// stop stops an instance, gracefully within timeout seconds or at once by force, its wait ended by ctx. A stopped instance is fine.
func (p *Project) stop(ctx context.Context, name string, force bool, timeout int) error {
	state, _, err := p.server.GetInstanceState(name)
	if err != nil {
		return fmt.Errorf("instance %s: %w", name, err)
	}

	if state.StatusCode == api.Stopped {
		return nil
	}

	err = p.changeState(ctx, name, api.InstanceStatePut{Action: "stop", Force: force, Timeout: timeout})
	if err != nil {
		return fmt.Errorf("stopping instance %s: %w", name, err)
	}

	return nil
}

// changeState asks for an instance's state change unless ctx has ended, and waits for it until ctx ends.
func (p *Project) changeState(ctx context.Context, name string, put api.InstanceStatePut) error {
	err := ctx.Err()
	if err != nil {
		return err
	}

	op, err := p.server.UpdateInstanceState(name, put, "")
	if err != nil {
		return err
	}

	return op.WaitContext(ctx)
}
