package substrate

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/lxc/incus/v7/shared/api"
)

const (
	// firmwareKey marks a project that finds the Secure Boot setting, its value the time it was created.
	firmwareKey = "user.virga.firmware"

	// firmwareLeft is the age at which such a project was left behind, by a process that was killed.
	firmwareLeft = time.Minute
)

// Unexported variables so the unit tests can shorten them.
var (
	firmwarePoll     = 200 * time.Millisecond
	firmwareDeadline = 30 * time.Second
)

// variables are a machine's UEFI variables, by GUID and then name.
type variables = map[string]map[string]*api.InstanceNVRAMVariable

// SecureBoot finds the security.secureboot that gives the host's machines firmware with Secure Boot, from what the generic firmware writes when an empty machine on the pool starts. The machine is gone when it returns, interrupted or not. It is false on a server without the API extension instance_nvram, which can't tell.
func (h *Host) SecureBoot(ctx context.Context, pool string) (bool, error) {
	if !h.server.HasExtension("instance_nvram") {
		return false, nil
	}

	h.deleteLeftFirmware()

	secureBoot, err := h.tryFirmware(ctx, pool)
	if err != nil && ctx.Err() == nil {
		return false, fmt.Errorf("finding out whether this host's UEFI firmware has Secure Boot: %w. Say it with VIRGA_SECUREBOOT=true or false for virga test, or with --secureboot or --secureboot=false for virga env create", err)
	}

	return secureBoot, err
}

// tryFirmware starts an empty machine on the generic firmware in a project of its own, reads the setting and deletes the project.
func (h *Host) tryFirmware(ctx context.Context, pool string) (secureBoot bool, err error) {
	name := fmt.Sprintf("vg-firmware-%08x", rand.Uint32())

	p, err := h.CreateProject(name, map[string]string{firmwareKey: time.Now().UTC().Format(time.RFC3339)})
	if err != nil {
		return false, err
	}

	defer func() { err = errors.Join(err, h.DeleteProject(name)) }()

	m, err := p.createFirmwareMachine(pool)
	if err != nil {
		return false, err
	}

	// Not ended by ctx, since a machine that is still starting can't be deleted.
	err = m.Start(context.WithoutCancel(ctx))
	if err != nil {
		return false, err
	}

	return awaitSetting(ctx, func() (variables, error) { return p.server.GetInstanceNVRAM(m.name) })
}

// deleteLeftFirmware deletes the projects of earlier calls that were killed. One it can't delete is noted and left to the next call, since another process may be deleting it too.
func (h *Host) deleteLeftFirmware() {
	projects, err := h.Projects()
	if err != nil {
		h.noted(err.Error())
	}

	for _, p := range projects {
		// A project that is gone meanwhile has no keys.
		keys, _ := p.Keys()

		created, err := time.Parse(time.RFC3339, keys[firmwareKey])
		if err != nil || time.Since(created) < firmwareLeft {
			continue
		}

		err = h.DeleteProject(p.name)
		if err != nil {
			h.noted(err.Error())
		}
	}
}

// createFirmwareMachine creates a stopped machine on the generic firmware with nothing to boot.
func (p *Project) createFirmwareMachine(pool string) (*Machine, error) {
	const name = "firmware"

	op, err := p.server.CreateInstance(api.InstancesPost{
		Name:   name,
		Type:   api.InstanceTypeVM,
		Source: api.InstanceSource{Type: "none"},
		InstancePut: api.InstancePut{
			Config:  map[string]string{"limits.cpu": "1", "limits.memory": "512MiB", "security.secureboot": "false"},
			Devices: map[string]map[string]string{"root": {"type": "disk", "path": "/", "pool": pool, "size": "1GiB"}},
		},
	})
	if err == nil {
		err = op.Wait()
	}

	if err != nil {
		return nil, fmt.Errorf("creating machine %s: %w", name, err)
	}

	return p.Machine(name), nil
}

// awaitSetting reads until settingOf knows, passing over reads that fail, since the firmware writes meanwhile.
func awaitSetting(ctx context.Context, read func() (variables, error)) (bool, error) {
	deadline := time.Now().Add(firmwareDeadline)
	last := errors.New("it wrote neither CustomMode nor BootOrder")

	for time.Now().Before(deadline) {
		vars, err := read()
		if err != nil {
			last = err
		}

		secureBoot, known := settingOf(vars)
		if known {
			return secureBoot, nil
		}

		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(firmwarePoll):
		}
	}

	return false, fmt.Errorf("the firmware didn't tell within %s: %w", firmwareDeadline, last)
}

// settingOf reads the setting from the variables the generic firmware wrote, known once it wrote enough to tell. A firmware built with Secure Boot writes CustomMode, and before BootOrder.
func settingOf(vars variables) (secureBoot, known bool) {
	if vars["c076ec0c-7028-4399-a072-71ee5c448b9f"]["CustomMode"] != nil {
		return false, true
	}

	booted := vars["8be4df61-93ca-11d2-aa0d-00e098032b8c"]["BootOrder"] != nil

	return booted, booted
}
