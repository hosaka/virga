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

// MachineSpec describes the virtual machine of one node, for
// [Project.CreateMachine].
type MachineSpec struct {
	// Name is the name of the machine. An environment gives a machine the
	// name of its node.
	Name string

	// CPU is the number of CPUs, which becomes the limits.cpu of the
	// instance.
	CPU int

	// Memory is the size of the memory, such as "4GiB". It becomes the
	// limits.memory of the instance.
	Memory string

	// SecureBoot is the security.secureboot of the instance.
	SecureBoot bool

	// Pool is the name of the storage pool for the root disk and the
	// drives.
	Pool string

	// RootSize is the size of the root disk, such as "50GiB".
	RootSize string

	// Bridge is the name of the network that the machine's network
	// interface is on.
	Bridge string

	// MAC is the MAC address of that interface.
	MAC string

	// Drives are the data drives of the machine.
	Drives []DriveSpec
}

// DriveSpec describes one data drive of a machine. Name is the name of the
// drive, and the machine gets a disk device of that name. Size is the size of
// the drive, such as "4GiB".
//
// [Project.CreateMachine] makes a block volume for the drive. The name of the
// volume is the name of the machine, a hyphen and the name of the drive, as in
// "node-1-data".
type DriveSpec struct{ Name, Size string }

// Machine is one virtual machine in a [Project]. In an environment, it is the
// machine of one node and has the name of the node. [Project.Machine] and the
// Machine method of [hosaka.cc/virga/internal/env.Env] return one.
//
// A Machine holds only the name of the machine. So a value doesn't prove that
// the machine exists, and each method asks the Incus server.
//
// In a scenario, [Machine.Exec] runs a command on the node. The methods that
// start, stop, snapshot and restore a machine record nothing about the
// environment, so a scenario calls the methods of
// [hosaka.cc/virga/harness.Cluster] for that, such as Kill and Snapshot.
type Machine struct {
	project *Project
	name    string
}

// CreateMachine creates the virtual machine that s describes and returns it.
// The machine is stopped and empty: it has a root disk without a system, a TPM
// and one network interface. CreateMachine also makes a block volume for each
// drive of s and attaches it to the machine as a disk.
//
// If CreateMachine fails, the volumes that it made before the failure stay.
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

// Machine returns the machine name of the project. It sends no request and
// doesn't make sure that the project has such a machine.
func (p *Project) Machine(name string) *Machine {
	return &Machine{project: p, name: name}
}

// driveVolume names a drive's block volume.
func driveVolume(machine, drive string) string {
	return machine + "-" + drive
}

// Name returns the name of the machine.
func (m *Machine) Name() string {
	return m.name
}

// AttachISO attaches the custom volume named volume, from the storage pool
// named pool, to the machine as the disk device named device. If the volume has
// an ISO image, the machine sees a CD-ROM. It works as [Machine.AttachDisk]
// does with the default bus.
func (m *Machine) AttachISO(device, pool, volume string, bootPriority int) error {
	return m.AttachDisk(device, pool, volume, "", bootPriority)
}

// AttachDisk attaches the custom volume named volume, from the storage pool
// named pool, to the machine as the disk device named device. If the machine
// has a device of that name already, AttachDisk replaces it.
//
// bus is the io.bus of the device, such as "virtio-scsi". If it is "", the
// device gets the default bus of Incus. If bootPriority is over 0, it becomes
// the boot.priority of the device. If it is 0, the device gets no
// boot.priority.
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

// Detach removes the device named device from the machine. A machine that has
// no such device is not an error.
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

// Start starts the machine and waits until Incus finished the start. It doesn't
// wait for the system in the machine. If ctx ended before the call, Start asks
// for nothing. If ctx ends during the wait, Start returns, and Incus can still
// start the machine.
func (m *Machine) Start(ctx context.Context) error {
	err := m.project.changeState(ctx, m.name, api.InstanceStatePut{Action: "start", Timeout: -1})
	if err != nil {
		return fmt.Errorf("machine %s: %w", m.name, err)
	}

	return nil
}

// Stop stops the machine. A machine that is stopped already is not an error.
//
// If grace is one second or more, Stop first asks the system in the machine to
// shut down, and waits that long. If the machine doesn't stop in that time, or
// the request fails, Stop stops the machine by force, as a power cut does. If
// grace is under one second, Stop stops the machine by force at once.
//
// ctx ends each wait of Stop.
func (m *Machine) Stop(ctx context.Context, grace time.Duration) error {
	seconds := int(grace.Seconds())
	if seconds > 0 && m.project.stop(ctx, m.name, false, seconds) == nil {
		return nil
	}

	return m.project.stop(ctx, m.name, true, -1)
}

// Running reports whether Incus has the machine in the state Running.
func (m *Machine) Running() (bool, error) {
	state, err := m.state()
	if err != nil {
		return false, err
	}

	return state.StatusCode == api.Running, nil
}

// Snapshot takes a snapshot named name of the machine and of each of its drive
// volumes. The drive volumes are the volumes that [Project.CreateMachine] made
// for the drives of the machine.
//
// The machine must be stopped. If it runs, Snapshot returns an error and takes
// no snapshot.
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

// Restore brings the machine and each of its drive volumes back to the snapshot
// name. The machine stays the same instance. It must be stopped, and Restore
// returns an error when it runs.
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

// RestoreSystem brings the machine back to the snapshot name and leaves its
// drive volumes as they are. So the root disk, the TPM and the firmware
// variables of the machine go back, and the data on its drives stays. The
// machine must be stopped, and RestoreSystem returns an error when it runs.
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

// Snapshots returns the names of the snapshots that the machine and each of its
// drive volumes all have. A name that one of them lacks isn't in the result.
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

// DeleteSnapshot deletes the snapshot name of the machine and of each of its
// drive volumes. A snapshot that isn't there is not an error.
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

// ConsoleLog returns what Incus has of the text that the machine wrote to its
// console. The text has the control sequences of a terminal in it, and
// [ReadableLines] takes them out.
//
// ConsoleLog gives the size of the log, or the error, to the Note of the host's
// [Trace].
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

// ReadableLines returns the lines of text in console, which is a console log as
// [Machine.ConsoleLog] returns it. It removes the control sequences of a
// terminal and the control characters, cuts the white space at both ends of
// each line, and leaves out the empty lines.
//
// A program that draws a screen writes many rows of the screen into one line of
// the log, and it writes a row again when it draws the screen again.
// ReadableLines gives each row a line of its own. Within one line of the log,
// it keeps a row that occurs more than once only at its last place.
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

// AgentReady reports whether the machine runs and the Incus agent in it
// answers. [Machine.Exec] needs the agent.
func (m *Machine) AgentReady() (bool, error) {
	state, err := m.state()
	if err != nil {
		return false, err
	}

	return state.StatusCode == api.Running && state.Processes >= 0, nil
}

// Exec runs the command argv in the machine and returns what the command wrote
// to its standard output. argv has the program and its arguments, and it can't
// be empty. No shell reads it.
//
// The command runs through the Incus agent in the machine, so
// [Machine.AgentReady] must report true first. On a node, it runs in IncusOS
// itself and not in an instance of the cluster.
//
// If the command exits with another code than 0, Exec returns the output with
// an error that has the exit code and what the command wrote to its standard
// error. ctx ends the wait for the command.
//
// Exec gives the command, its error and its output to the Note of the host's
// [Trace].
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
