package substrate

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"
)

// MachineSpec describes a node's virtual machine.
type MachineSpec struct {
	Name       string
	CPU        int
	Memory     string
	SecureBoot bool
	Pool       string
	RootSize   string
	Bridge     string
	MAC        string
	Drives     []DriveSpec
}

// DriveSpec is a data drive: a block volume attached as a disk named after the drive.
type DriveSpec struct{ Name, Size string }

// Machine is a virtual machine in a project.
type Machine struct {
	project *Project
	name    string
}

// CreateMachine creates a stopped, empty virtual machine and a block volume for each of its drives.
func (p *Project) CreateMachine(s MachineSpec) (*Machine, error) {
	devices := map[string]map[string]string{
		"root": {"type": "disk", "path": "/", "pool": s.Pool, "size": s.RootSize, "io.bus": "virtio-scsi"},
		"vtpm": {"type": "tpm"},
		"eth0": {"type": "nic", "network": s.Bridge, "hwaddr": s.MAC},
	}

	for _, d := range s.Drives {
		volume := driveVolume(s.Name, d.Name)

		err := p.server.CreateStoragePoolVolume(s.Pool, api.StorageVolumesPost{
			Name:             volume,
			Type:             "custom",
			ContentType:      "block",
			StorageVolumePut: api.StorageVolumePut{Config: map[string]string{"size": d.Size}},
		})
		if err != nil {
			return nil, fmt.Errorf("creating volume %s: %w", volume, err)
		}

		devices[d.Name] = map[string]string{"type": "disk", "pool": s.Pool, "source": volume, "io.bus": "virtio-scsi"}
	}

	op, err := p.server.CreateInstance(api.InstancesPost{
		Name:   s.Name,
		Type:   api.InstanceTypeVM,
		Source: api.InstanceSource{Type: "none"},
		InstancePut: api.InstancePut{
			Config: map[string]string{
				"limits.cpu":          strconv.Itoa(s.CPU),
				"limits.memory":       s.Memory,
				"security.secureboot": strconv.FormatBool(s.SecureBoot),
				"systemd.credential.fully-enable-incus-agent": "true",
			},
			Devices: devices,
		},
	})
	if err == nil {
		err = op.Wait()
	}

	if err != nil {
		return nil, fmt.Errorf("creating machine %s: %w", s.Name, err)
	}

	return p.Machine(s.Name), nil
}

// Machine is the project's machine of that name.
func (p *Project) Machine(name string) *Machine {
	return &Machine{project: p, name: name}
}

// driveVolume names a drive's block volume.
func driveVolume(machine, drive string) string {
	return machine + "-" + drive
}

// Name is the machine's name.
func (m *Machine) Name() string {
	return m.name
}

// AttachISO attaches an ISO volume as the device, a CD-ROM. A bootPriority of 0 leaves boot.priority unset.
func (m *Machine) AttachISO(device, pool, volume string, bootPriority int) error {
	return m.AttachDisk(device, pool, volume, "", bootPriority)
}

// AttachDisk attaches a volume as the device, a disk on the bus, Incus's default bus with "". A bootPriority of 0 leaves boot.priority unset.
func (m *Machine) AttachDisk(device, pool, volume, bus string, bootPriority int) error {
	d := map[string]string{"type": "disk", "pool": pool, "source": volume}
	if bus != "" {
		d["io.bus"] = bus
	}

	if bootPriority > 0 {
		d["boot.priority"] = strconv.Itoa(bootPriority)
	}

	return m.update(func(put *api.InstancePut) { put.Devices[device] = d })
}

// Detach removes a device.
func (m *Machine) Detach(device string) error {
	return m.update(func(put *api.InstancePut) { delete(put.Devices, device) })
}

func (m *Machine) update(change func(*api.InstancePut)) error {
	inst, etag, err := m.project.server.GetInstance(m.name)
	if err != nil {
		return fmt.Errorf("machine %s: %w", m.name, err)
	}

	put := inst.Writable()
	change(&put)

	return m.wait(m.project.server.UpdateInstance(m.name, put, etag))
}

// Start starts the machine, its wait ended by ctx.
func (m *Machine) Start(ctx context.Context) error {
	err := m.project.changeState(ctx, m.name, api.InstanceStatePut{Action: "start", Timeout: -1})
	if err != nil {
		return fmt.Errorf("machine %s: %w", m.name, err)
	}

	return nil
}

// Stop shuts the machine down within grace, then stops it by force, each wait ended by ctx. A stopped machine is fine.
func (m *Machine) Stop(ctx context.Context, grace time.Duration) error {
	seconds := int(grace.Seconds())
	if seconds > 0 && m.project.stop(ctx, m.name, false, seconds) == nil {
		return nil
	}

	return m.project.stop(ctx, m.name, true, -1)
}

// Running tells whether the machine runs.
func (m *Machine) Running() (bool, error) {
	state, err := m.state()
	if err != nil {
		return false, err
	}

	return state.StatusCode == api.Running, nil
}

// Snapshot snapshots the stopped machine and each of its drive volumes under one name.
func (m *Machine) Snapshot(name string) error {
	err := m.stopped()
	if err != nil {
		return err
	}

	volumes, err := m.drives()
	if err != nil {
		return err
	}

	err = m.wait(m.project.server.CreateInstanceSnapshot(m.name, api.InstanceSnapshotsPost{Name: name}))
	if err != nil {
		return fmt.Errorf("snapshot %s: %w", name, err)
	}

	for _, v := range volumes {
		err := m.wait(m.project.server.CreateStoragePoolVolumeSnapshot(v.pool, "custom", v.name, api.StorageVolumeSnapshotsPost{Name: name}))
		if err != nil {
			return fmt.Errorf("snapshot %s of volume %s: %w", name, v.name, err)
		}
	}

	return nil
}

// Restore brings the stopped machine and each of its drive volumes back to a snapshot, without recreating the machine.
func (m *Machine) Restore(name string) error {
	err := m.RestoreSystem(name)
	if err != nil {
		return err
	}

	volumes, err := m.drives()
	if err != nil {
		return err
	}

	for _, v := range volumes {
		vol, etag, err := m.project.server.GetStoragePoolVolume(v.pool, "custom", v.name)
		if err != nil {
			return fmt.Errorf("volume %s: %w", v.name, err)
		}

		put := vol.Writable()
		put.Restore = name

		err = m.project.server.UpdateStoragePoolVolume(v.pool, "custom", v.name, put, etag)
		if err != nil {
			return fmt.Errorf("restoring snapshot %s of volume %s: %w", name, v.name, err)
		}
	}

	return nil
}

// RestoreSystem brings the stopped machine back to a snapshot, its root disk, TPM and firmware variables, and leaves its drive volumes as they are.
func (m *Machine) RestoreSystem(name string) error {
	err := m.stopped()
	if err != nil {
		return err
	}

	err = m.wait(m.project.server.UpdateInstance(m.name, api.InstancePut{Restore: name}, ""))
	if err != nil {
		return fmt.Errorf("restoring snapshot %s: %w", name, err)
	}

	return nil
}

// Snapshots are the names of the snapshots the machine and each of its drive volumes all have.
func (m *Machine) Snapshots() ([]string, error) {
	names, err := m.project.server.GetInstanceSnapshotNames(m.name)
	if err != nil {
		return nil, fmt.Errorf("snapshots of machine %s: %w", m.name, err)
	}

	volumes, err := m.drives()
	if err != nil {
		return nil, err
	}

	for _, v := range volumes {
		has, err := m.project.server.GetStoragePoolVolumeSnapshotNames(v.pool, "custom", v.name)
		if err != nil {
			return nil, fmt.Errorf("snapshots of volume %s: %w", v.name, err)
		}

		names = slices.DeleteFunc(names, func(n string) bool { return !slices.Contains(has, n) })
	}

	return names, nil
}

// DeleteSnapshot deletes the snapshot of the machine and of each of its drive volumes. A missing one is fine.
func (m *Machine) DeleteSnapshot(name string) error {
	err := m.wait(m.project.server.DeleteInstanceSnapshot(m.name, name))
	if err != nil && !api.StatusErrorCheck(err, http.StatusNotFound) {
		return fmt.Errorf("deleting snapshot %s: %w", name, err)
	}

	volumes, err := m.drives()
	if err != nil {
		return err
	}

	for _, v := range volumes {
		err := m.wait(m.project.server.DeleteStoragePoolVolumeSnapshot(v.pool, "custom", v.name, name))
		if err != nil && !api.StatusErrorCheck(err, http.StatusNotFound) {
			return fmt.Errorf("deleting snapshot %s of volume %s: %w", name, v.name, err)
		}
	}

	return nil
}

type volumeRef struct{ pool, name string }

// drives are the machine's drive volumes, the disks whose source is named after the machine and the device.
func (m *Machine) drives() ([]volumeRef, error) {
	inst, _, err := m.project.server.GetInstance(m.name)
	if err != nil {
		return nil, fmt.Errorf("machine %s: %w", m.name, err)
	}

	var volumes []volumeRef

	for device, d := range inst.Devices {
		if d["type"] == "disk" && d["source"] == driveVolume(m.name, device) {
			volumes = append(volumes, volumeRef{pool: d["pool"], name: d["source"]})
		}
	}

	return volumes, nil
}

// stopped refuses a machine that runs.
func (m *Machine) stopped() error {
	running, err := m.Running()
	if err != nil {
		return err
	}

	if running {
		return fmt.Errorf("machine %s runs, stop it first", m.name)
	}

	return nil
}

// ConsoleLog is what the machine has written to its console, noted by its size.
func (m *Machine) ConsoleLog() (string, error) {
	log, err := m.consoleLog()
	if err != nil {
		m.project.host.noted(fmt.Sprintf("console %s: %v", m.name, err))

		return "", err
	}

	m.project.host.noted(fmt.Sprintf("console %s: %d bytes", m.name, len(log)))

	return log, nil
}

func (m *Machine) consoleLog() (string, error) {
	log, err := m.project.server.GetInstanceConsoleLog(m.name, &incus.InstanceConsoleLogArgs{})
	if err != nil {
		return "", fmt.Errorf("console log of %s: %w", m.name, err)
	}

	defer log.Close()

	data, err := io.ReadAll(log)
	if err != nil {
		return "", fmt.Errorf("console log of %s: %w", m.name, err)
	}

	return string(data), nil
}

// controlSequence is a terminal's CSI or OSC sequence, or a shorter escape sequence such as a charset selection, with a CSI's first parameter and final byte.
var controlSequence = regexp.MustCompile(`\x1b(?:\[(\d*)[0-?]*[ -/]*([@-~])|\][^\x07\x1b]*(?:\x07|\x1b\\)|[ -/]+[0-~]|[0-~])`)

// ReadableLines are the lines of text a console log draws, without control sequences, control characters and outer whitespace, the rows of a redrawn screen each once.
func ReadableLines(console string) []string {
	var lines []string

	for line := range strings.Lines(console) {
		var rows []string

		for row := range strings.SplitSeq(screenRows(line), "\n") {
			row = strings.TrimSpace(strings.Map(func(r rune) rune {
				if unicode.IsControl(r) && r != '\t' {
					return -1
				}

				return r
			}, row))
			if row != "" {
				rows = append(rows, row)
			}
		}

		lines = append(lines, lastOccurrences(rows)...)
	}

	return lines
}

// screenRows is line without its control sequences, with a line break where the cursor goes to another row or the display is erased, and a space where it moves along its row.
func screenRows(line string) string {
	row := ""

	return controlSequence.ReplaceAllStringFunc(line, func(sequence string) string {
		csi := controlSequence.FindStringSubmatch(sequence)

		switch csi[2] {
		case "J":
			return "\n"
		case "H", "f":
			to := cmp.Or(strings.TrimLeft(csi[1], "0"), "1")
			if to == row {
				return " "
			}

			row = to

			return "\n"
		default:
			return ""
		}
	})
}

// lastOccurrences are rows without those that occur again later, which a screen's redraws are.
func lastOccurrences(rows []string) []string {
	last := make(map[string]int, len(rows))
	for i, row := range rows {
		last[row] = i
	}

	var kept []string

	for i, row := range rows {
		if last[row] == i {
			kept = append(kept, row)
		}
	}

	return kept
}

// AgentReady tells whether the machine's agent answers, which it does once it reports a process count.
func (m *Machine) AgentReady() (bool, error) {
	state, err := m.state()
	if err != nil {
		return false, err
	}

	return state.StatusCode == api.Running && state.Processes >= 0, nil
}

// Exec runs a command through the agent and returns its standard output. A non-zero exit is an error with its stderr. The command is noted with its error and its output.
func (m *Machine) Exec(ctx context.Context, argv ...string) (string, error) {
	out, err := m.exec(ctx, argv...)

	head := fmt.Sprintf("agent %s: %s", m.name, strings.Join(argv, " "))
	if err != nil {
		head += ": " + err.Error()
	}

	lines := []string{head}
	for line := range strings.Lines(out) {
		lines = append(lines, "  "+strings.TrimRight(line, "\r\n"))
	}

	m.project.host.noted(lines...)

	return out, err
}

func (m *Machine) exec(ctx context.Context, argv ...string) (string, error) {
	var stdout, stderr bytes.Buffer

	done := make(chan bool)

	op, err := m.project.server.ExecInstance(m.name, api.InstanceExecPost{Command: argv, WaitForWS: true}, &incus.InstanceExecArgs{
		Stdout:   &stdout,
		Stderr:   &stderr,
		DataDone: done,
	})
	if err != nil {
		return "", fmt.Errorf("%s: exec %s: %w", m.name, argv[0], err)
	}

	err = op.WaitContext(ctx)
	if err != nil {
		return "", fmt.Errorf("%s: exec %s: %w", m.name, argv[0], err)
	}

	select {
	case <-done:
	case <-ctx.Done():
		return "", ctx.Err()
	}

	code, ok := op.Get().Metadata["return"].(float64)
	if !ok {
		return "", fmt.Errorf("%s: exec %s: no exit code", m.name, argv[0])
	}

	if code != 0 {
		return stdout.String(), fmt.Errorf("%s: %s exited with %d: %s", m.name, strings.Join(argv, " "), int(code), strings.TrimSpace(stderr.String()))
	}

	return stdout.String(), nil
}

func (m *Machine) state() (*api.InstanceState, error) {
	state, _, err := m.project.server.GetInstanceState(m.name)
	if err != nil {
		return nil, fmt.Errorf("machine %s: %w", m.name, err)
	}

	return state, nil
}

func (m *Machine) wait(op incus.Operation, err error) error {
	if err == nil {
		err = op.Wait()
	}

	if err != nil {
		return fmt.Errorf("machine %s: %w", m.name, err)
	}

	return nil
}
