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

	// firmwareLeft is the age at which such a project was left behind, by a process that was killed. A check and its deletion are over by then.
	firmwareLeft = 2 * time.Minute
)

// Unexported variables so the unit tests can shorten them.
var (
	firmwarePoll  = 200 * time.Millisecond
	firmwareLimit = 30 * time.Second // for the machine to tell, counted from before its creation, and again for its deletion
)

// variables are a machine's UEFI variables, by GUID and then name.
type variables = map[string]map[string]*api.InstanceNVRAMVariable

// SecureBoot finds the security.secureboot that the machines on this server
// need so that their firmware has Secure Boot, and returns it. An environment
// uses the result for all of its machines.
//
// SecureBoot makes a project of its own with an empty machine on the storage
// pool named pool. It starts the machine with security.secureboot off and reads
// the UEFI variables that the firmware writes. If that firmware has Secure Boot
// already, the result is false. If it doesn't, the result is true.
//
// SecureBoot gives up if the firmware doesn't tell within 30 seconds, counted
// from the moment that SecureBoot starts to make the project. It deletes its
// project before it returns, also when ctx ends, and the deletion has 30
// seconds again. If it can't delete the project, the error has the incus
// command that does. SecureBoot also deletes the projects that earlier calls
// left behind because their process was killed. It takes a project of this kind
// as left behind when the project is over two minutes old.
//
// On a server without the API extension instance_nvram, SecureBoot can't read
// the variables, and it returns false with a nil error. If it can't find the
// setting for another reason, the text of the error says how to give the
// setting by hand.
func (h *Host) SecureBoot(ctx context.Context, pool string) (bool, error) {
	if !h.server.HasExtension("instance_nvram") {
		h.noted("security.secureboot is false unless it is given, since an Incus without the API extension instance_nvram can't tell what the host's firmware needs")

		return false, nil
	}

	h.deleteLeftFirmware(ctx)

	secureBoot, err := h.tryFirmware(ctx, pool)
	if err == nil {
		h.noted(fmt.Sprintf("found security.secureboot=%t from the host's firmware", secureBoot))

		return secureBoot, nil
	}

	if ctx.Err() != nil {
		return false, err
	}

	if errors.Is(err, context.DeadlineExceeded) {
		err = fmt.Errorf("it took longer than %s: %w", firmwareLimit, err)
	}

	return false, fmt.Errorf("Virga couldn't find out whether this host's UEFI firmware has Secure Boot: %w. Set it yourself, with VIRGA_SECUREBOOT=true or false for virga test, or with --secureboot or --secureboot=false for virga env create", err)
}

// tryFirmware starts an empty machine on the generic firmware in a project of its own, reads the setting and deletes the project.
func (h *Host) tryFirmware(ctx context.Context, pool string) (secureBoot bool, err error) {
	name := fmt.Sprintf("vg-firmware-%08x", rand.Uint32())
	deadline := time.Now().Add(firmwareLimit)

	// Not ended by ctx, since a machine that is still being made or started can't be deleted.
	limited, cancel := context.WithDeadline(context.WithoutCancel(ctx), deadline)
	defer cancel()

	p, err := h.within(limited).createProject(name, "A Virga check of the host's firmware for Secure Boot", map[string]string{firmwareKey: time.Now().UTC().Format(time.RFC3339)})
	if err != nil {
		return false, err
	}

	defer func() { err = errors.Join(err, h.deleteFirmware(ctx, name)) }()

	m, err := p.createFirmwareMachine(limited, pool)
	if err != nil {
		return false, err
	}

	err = m.Start(limited)
	if err != nil {
		return false, err
	}

	return awaitSetting(ctx, deadline, func() (variables, error) { return p.server.GetInstanceNVRAM(m.name) })
}

// deleteFirmware deletes the project name within firmwareLimit, interrupted or not, and says how to do it by hand when it can't.
func (h *Host) deleteFirmware(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), firmwareLimit)
	defer cancel()

	err := h.deleteProject(ctx, name)
	if err != nil {
		return fmt.Errorf("project %s is left behind: %w. incus project delete --force %s:%s removes it", name, err, Remote, name)
	}

	return nil
}

// deleteLeftFirmware deletes the projects of earlier calls that were killed, for firmwareLimit at most. One it can't delete is noted and left to the next call, since another process may be deleting it too.
func (h *Host) deleteLeftFirmware(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, firmwareLimit)
	defer cancel()

	projects, err := h.within(ctx).Projects()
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

		err = h.deleteProject(ctx, p.name)
		if err != nil {
			h.noted(err.Error())
		}
	}
}

// createFirmwareMachine creates a stopped machine on the generic firmware with nothing to boot.
func (p *Project) createFirmwareMachine(ctx context.Context, pool string) (*Machine, error) {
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
		err = op.WaitContext(ctx)
	}

	if err != nil {
		return nil, fmt.Errorf("creating machine %s: %w", name, err)
	}

	return p.Machine(name), nil
}

// awaitSetting reads until settingOf knows or deadline, passing over reads that fail, since the firmware writes meanwhile.
func awaitSetting(ctx context.Context, deadline time.Time, read func() (variables, error)) (bool, error) {
	var last error

	for time.Now().Before(deadline) {
		vars, err := read()
		if !errors.Is(err, context.DeadlineExceeded) {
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

	if last == nil {
		last = errors.New("it wrote neither CustomMode nor BootOrder")
	}

	return false, fmt.Errorf("the firmware didn't tell within %s: %w", firmwareLimit, last)
}

// settingOf reads the setting from the variables the generic firmware wrote, known once it wrote enough to tell. A firmware built with Secure Boot writes CustomMode, and before BootOrder.
func settingOf(vars variables) (secureBoot, known bool) {
	if vars["c076ec0c-7028-4399-a072-71ee5c448b9f"]["CustomMode"] != nil {
		return false, true
	}

	booted := vars["8be4df61-93ca-11d2-aa0d-00e098032b8c"]["BootOrder"] != nil

	return booted, booted
}
