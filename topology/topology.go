// Package topology has the description of a cluster: its nodes, their drives
// and one section for each module.
//
// You write the description as YAML, in the file topology.yaml of your virga/
// directory. That directory is the Go module in your repository that holds the
// setup of Virga: its modules, its topology and its tests. Its main.go gives
// the YAML to [hosaka.cc/virga.Topology], and Virga hands the [Topology] on to
// every module:
//
//   - in the Topology field of a [hosaka.cc/virga/module.Target],
//   - in the Topology field of a [hosaka.cc/virga/model.Cluster], which is the
//     model of a cluster,
//   - as an argument of [hosaka.cc/virga/module.Seeder.Seeds].
//
// A module author reads two things from a topology. [Topology.Nodes] has the
// nodes and their drives. [Topology.Section] decodes the section of your module
// into a struct of your own, so each module has settings of its own in the same
// file. Read [Topology] first, and then [Topology.Section].
//
// # One description for two clusters
//
// The same topology describes a real cluster and the environment that stands in
// for it in a test. An environment is a virtual cluster that Virga builds, with
// one virtual machine for each node of the topology. So some fields are for one
// of the two only:
//
//   - The Address of a [Node], the ID of a [Drive] and [Hardware] are for the
//     real nodes.
//   - [Virtual] has the sizes of the virtual machines.
//
// A topology gives an address to every node or to none. [Topology.Real] reports
// whether every node has one.
//
// # What Virga calls
//
// Virga itself calls [Parse], [Topology.Validate], [Topology.CheckModules] and
// [Topology.WithoutHardware], and a module calls none of them on the topology
// that it gets. A test can make a topology of its own with [Parse], [MustParse]
// or [Reference].
package topology

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/lxc/incus-os/incus-osd/api/seed"
	"github.com/lxc/incus/v7/shared/units"
	"go.yaml.in/yaml/v4"
)

const (
	defaultCPU       = 2
	defaultMemory    = "4GiB"
	defaultRoot      = "50GiB"
	defaultDriveSize = "4GiB"
	defaultTimezone  = "UTC"

	// incusPort is where a node's Incus answers when its address names no port.
	incusPort = "8443"

	// IncusOS refuses to install on a smaller disk.
	minimumRoot = 50 * 1024 * 1024 * 1024
)

var driveName = regexp.MustCompile(`^[A-Za-z0-9]{1,30}$`)

// hostName is labels of letters, digits and hyphens. The last has a letter, so an IP address with a mistake in it isn't one.
var hostName = regexp.MustCompile(`^([A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?\.)*([A-Za-z0-9][A-Za-z0-9-]*)?[A-Za-z]([A-Za-z0-9-]*[A-Za-z0-9])?\.?$`)

// Device names a machine already uses, so no drive may take them.
var reservedDrives = map[string]bool{"root": true, "vtpm": true, "eth0": true, "install": true, "seed": true}

// Topology is the description of one cluster. Its fields are the keys of the
// YAML document, in lower case.
//
// Virga gives the same Topology value to every module, so read it and don't
// change it.
type Topology struct {
	// Name is the name of the topology. It can't be empty. An environment
	// that Virga builds from the topology gets this name, unless the user
	// names another.
	Name string `json:"name" yaml:"name"`

	// Release is the version of IncusOS that a new environment installs,
	// such as "202612151427". If it is "", Virga takes the newest release
	// on the channel stable at the time when it creates the environment.
	// The flag --release of virga env create comes before this field, and a
	// test run can name another channel.
	Release string `json:"release" yaml:"release,omitempty"`

	// Domain is the DNS domain of the nodes, such as "virga.test". A node
	// gets it when IncusOS installs, unless the Hardware of the node sets
	// another.
	Domain string `json:"domain" yaml:"domain"`

	// Timezone is the time zone of the nodes, such as "Europe/Berlin". A
	// node gets it when IncusOS installs, unless the Hardware of the node
	// sets another. Parse sets "UTC" when the YAML names none.
	Timezone string `json:"timezone" yaml:"timezone"`

	// Nodes are the nodes of the cluster, in the order of the YAML.
	Nodes []Node `json:"nodes" yaml:"nodes"`

	// Virtual has the sizes of the virtual machines of an environment.
	Virtual Virtual `json:"virtual" yaml:"virtual"`

	// Modules has the section of each module, by the name of the module, as
	// the YAML decoder left it. Read a section with Section, which decodes
	// it into a type of your own.
	Modules map[string]any `json:"modules,omitempty" yaml:"modules,omitempty"`
}

// Node is one node of the cluster, which is one machine.
type Node struct {
	// Name is the name of the node. It can't be empty, and no two nodes of
	// a topology have the same name. A model has the node under this name,
	// and the node gets it as its host name when IncusOS installs, unless
	// the Hardware of the node sets another.
	Name string `json:"name" yaml:"name"`

	// Address is where the Incus API of a real node answers, as a host or
	// as host:port. The host is an IP address or a host name, and an IPv6
	// address that has a port is in square brackets. It is "" in a topology
	// that gives its nodes no addresses. Endpoint returns the address with
	// its port.
	Address string `json:"address,omitempty" yaml:"address,omitempty"`

	// Drives are the data drives of the node. The disk that IncusOS
	// installs on is not one of them.
	Drives []Drive `json:"drives,omitempty" yaml:"drives,omitempty"`

	// Hardware has the seeds of IncusOS for the node when it is real
	// hardware. It is the zero value in the topology of a target and of a
	// model, because Virga takes it out before it gives the topology to
	// them.
	Hardware Hardware `json:"hardware,omitzero" yaml:"hardware,omitempty"`
}

// Drive is one data drive of a node. The section of a module names a drive by
// its Name and not by its device, so the same section fits every node, real or
// virtual.
type Drive struct {
	// Name is the name of the drive in the topology. A drive has the same
	// name on every node that has it. The name is 1 to 30 letters and
	// digits, and it can't be root, vtpm, eth0, install or seed, because a
	// virtual machine has devices with those names.
	Name string `json:"name" yaml:"name"`

	// ID is the name of the drive of a real node under /dev/disk/by-id,
	// without that directory. It is "" when the topology doesn't say, and a
	// virtual node doesn't use it. DriveID of hosaka.cc/virga/incusos
	// returns the path of a drive on either kind of node.
	ID string `json:"id,omitempty" yaml:"id,omitempty"`
}

// Hardware has the seeds of a real node. The seeds are the files from which
// IncusOS reads the configuration of a node during the install. Each field is
// one seed in the type of IncusOS, so the YAML under hardware has the keys of
// the seed files of IncusOS. The reference of IncusOS for its seeds describes
// every key. A field is nil when the YAML doesn't have that seed.
//
// The command virga incusos media reads the hardware when it builds the image
// that installs the node. It adds to these seeds, for example the host name of
// the node and the application incus.
//
// The hardware can hold a password or a private key. So Virga takes it out,
// with [Topology.WithoutHardware], before it gives the topology to a target, to
// a model or to an environment. Only the local commands of the modules, such as
// virga incusos media, work with the hardware. Such a command gets the topology
// with it in the Topology of its [hosaka.cc/virga/op.LocalInput].
type Hardware struct {
	// Install selects the disk that IncusOS installs on, and says whether
	// to overwrite data on it. virga incusos media refuses a node without
	// it.
	Install *seed.Install `json:"install,omitempty" yaml:"install,omitempty"`

	// Network has the interfaces, bonds, VLANs, DNS, time and proxy of the
	// node.
	Network *seed.Network `json:"network,omitempty" yaml:"network,omitempty"`

	// Update has the channel that the node follows for its updates, and how
	// often it looks for them.
	Update *seed.Update `json:"update,omitempty" yaml:"update,omitempty"`

	// Provider names the server that the updates come from.
	Provider *seed.Provider `json:"provider,omitempty" yaml:"provider,omitempty"`

	// Services has the services of IncusOS, such as ovn, tailscale or
	// iscsi.
	Services *seed.Services `json:"services,omitempty" yaml:"services,omitempty"`

	// Applications are the applications that IncusOS installs beside Incus,
	// such as gpu-support.
	Applications *seed.Applications `json:"applications,omitempty" yaml:"applications,omitempty"`
}

// Virtual has the sizes of the virtual machines of an environment. Every node
// of the environment gets a machine of these sizes. A size is a number with a
// unit, such as "4GiB".
type Virtual struct {
	// CPU is the number of CPUs of each machine, 1 or more. Parse sets 2
	// when the YAML names none.
	CPU int `json:"cpu" yaml:"cpu"`

	// Memory is the size of the memory of each machine. Parse sets "4GiB"
	// when the YAML names none.
	Memory string `json:"memory" yaml:"memory"`

	// Root is the size of the disk that IncusOS installs on. It can't be
	// below 50GiB, because IncusOS refuses to install on a smaller disk.
	// Parse sets "50GiB" when the YAML names none.
	Root string `json:"root" yaml:"root"`

	// Drives has the size of a data drive, by the Name of the Drive. A
	// drive that it doesn't name has 4GiB. DriveSize of Topology returns
	// the size in both cases.
	Drives map[string]string `json:"drives,omitempty" yaml:"drives,omitempty"`
}

// Parse reads a topology from YAML and returns it. It sets a default where the
// YAML names no value: the time zone "UTC", and 2 CPUs, "4GiB" of memory and a
// root disk of "50GiB" for the virtual machines. Then it makes sure that the
// topology is valid, as [Topology.Validate] does.
//
// Parse returns an error when the YAML has a field that a topology doesn't
// have, a field twice or a value of the wrong type. That error names the lines
// and quotes nothing of the YAML, because the hardware of a node can hold a
// secret. Each error of Parse starts with "topology: ".
func Parse(data []byte) (*Topology, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)

	t := &Topology{}

	err := dec.Decode(t)
	if err != nil {
		return nil, errors.New("topology: " + misread(err))
	}

	t.applyDefaults()

	err = t.Validate()
	if err != nil {
		return nil, err
	}

	return t, nil
}

// misread says where the YAML of err isn't a topology's. It leaves the YAML library's words out, which may quote a node's hardware.
func misread(err error) string {
	misfits, ok := errors.AsType[*yaml.LoadErrors](err)
	if ok {
		var lines []string
		for _, e := range misfits.Errors {
			lines = append(lines, strconv.Itoa(e.Mark.Line))
		}

		return "an unknown or repeated field or a wrong value at line " + strings.Join(slices.Compact(lines), ", ")
	}

	broken, ok := errors.AsType[*yaml.LoadError](err)
	if ok && broken.Mark.Line > 0 {
		return fmt.Sprintf("not valid YAML at line %d", broken.Mark.Line)
	}

	return "not a YAML document"
}

// MustParse reads a topology as [Parse] does, and panics when Parse returns an
// error. It is for a topology that the program carries in its own code, such as
// the one of a test.
func MustParse(data []byte) *Topology {
	t, err := Parse(data)
	if err != nil {
		panic(err)
	}

	return t
}

// Load reads a topology from the YAML file at path, as [Parse] does. An error
// of Parse starts with path.
func Load(path string) (*Topology, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	t, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	return t, nil
}

// YAML returns the topology as a YAML document that [Parse] reads back. The
// document has the whole topology, with the hardware of each node that has one.
func (t *Topology) YAML() ([]byte, error) {
	return yaml.Marshal(t)
}

// Endpoint returns the host and port of the Incus API of the node, as
// host:port. If Address names no port, the port is 8443. An IPv6 address is in
// square brackets. Endpoint returns "" for a node without an address.
func (n Node) Endpoint() string {
	if n.Address == "" {
		return ""
	}

	host, port := splitAddress(n.Address)

	return net.JoinHostPort(host, cmp.Or(port, incusPort))
}

// splitAddress splits a host or host:port, whose port is empty when it names none. An IPv6 host may be in brackets.
func splitAddress(address string) (host, port string) {
	host, port, err := net.SplitHostPort(address)
	if err == nil {
		return host, port
	}

	return strings.TrimSuffix(strings.TrimPrefix(address, "["), "]"), ""
}

// Real reports whether the topology describes real hardware, which is the case
// when it has a node and every node has an address.
func (t *Topology) Real() bool {
	return len(t.Nodes) > 0 && !slices.ContainsFunc(t.Nodes, func(n Node) bool { return n.Address == "" })
}

// WithoutHardware returns a copy of the topology in which the [Hardware] of
// every node is the zero value. The copy shares no memory with t, so a change
// to one doesn't show in the other. It panics when the topology can't be
// written as YAML.
//
// Virga calls it when it starts, so that the hardware, which can hold a secret,
// goes no further than the commands that need it.
func (t *Topology) WithoutHardware() *Topology {
	bare := *t
	bare.Nodes = slices.Clone(t.Nodes)

	for i := range bare.Nodes {
		bare.Nodes[i].Hardware = Hardware{}
	}

	// A round trip through YAML copies the modules' sections, whatever their types.
	data, err := bare.YAML()
	if err != nil {
		panic(fmt.Sprintf("topology %s: %v", t.Name, err))
	}

	out := &Topology{}

	err = yaml.Unmarshal(data, out)
	if err != nil {
		panic(fmt.Sprintf("topology %s: %v", t.Name, err))
	}

	return out
}

// VirtualDriveID returns the path of the drive d on a virtual node:
// "/dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_incus_" and then the Name of d. The
// path is the same on every virtual node that has the drive. It doesn't use the
// ID of d, which is for a real node.
func VirtualDriveID(d Drive) string {
	return "/dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_incus_" + d.Name
}

// DriveSize returns the size that the drive named drive has on a virtual node,
// such as "4GiB". It is the entry of the drive in the Drives of [Virtual]. For
// a drive without an entry, or with an empty one, it returns "4GiB". It doesn't
// make sure that a node has the drive.
func (t *Topology) DriveSize(drive string) string {
	size, ok := t.Virtual.Drives[drive]
	if !ok || size == "" {
		return defaultDriveSize
	}

	return size
}

// Section decodes the section of the module named module into out. module is
// the Name of your module, and out is a pointer to a struct of your own, whose
// fields take the keys of their yaml tags. The linstor module of Virga reads
// its section in this way:
//
//	var s Settings
//	found, err := t.Section("linstor", &s)
//
// If the topology has no section for the module, found is false, err is nil and
// out stays as it was. If the section has a key that out has no field for, or a
// value of the wrong type, Section returns found as true and an error that
// names the topology and the module.
//
// Section doesn't judge the values. Your module does that.
//
// t can't be nil. The Topology of a [hosaka.cc/virga/module.Target] is nil for
// a real cluster without a topology, so make sure that it isn't nil before you
// call Section there.
func (t *Topology) Section(module string, out any) (found bool, err error) {
	section, ok := t.Modules[module]
	if !ok {
		return false, nil
	}

	data, err := yaml.Marshal(section)
	if err != nil {
		return true, fmt.Errorf("topology %s: the section of module %s: %w", t.Name, module, err)
	}

	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)

	err = dec.Decode(out)
	if err != nil {
		return true, fmt.Errorf("topology %s: the section of module %s: %w", t.Name, module, err)
	}

	return true, nil
}

// CheckModules returns an error when the topology has a section for a module
// that names doesn't have. names are the names of the modules that Virga
// loaded. The error names one such section, the first by the name of its
// module, and it tells the user how to load the module.
//
// Virga calls CheckModules when it starts, so a module gets only a topology
// that passed.
func (t *Topology) CheckModules(names []string) error {
	for _, module := range slices.Sorted(maps.Keys(t.Modules)) {
		if !slices.Contains(names, module) {
			return fmt.Errorf("topology %s has a section for module %s, which isn't loaded. Import the module in virga/main.go, add it to Modules there and run go mod tidy in virga/", t.Name, module)
		}
	}

	return nil
}

// Validate returns an error when the topology breaks one of these rules, and
// nil when it keeps them all:
//
//   - The topology has a name.
//   - Every node has a name, and no two nodes have the same name.
//   - The name of every drive is 1 to 30 letters and digits, and it is not
//     root, vtpm, eth0, install or seed.
//   - Every node has an address or no node has one.
//   - An address is a host or host:port. The host is an IP address or a host
//     name, and the port is a number from 1 to 65535.
//   - No two nodes have the same address and port.
//   - The virtual machines have 1 CPU or more.
//   - The memory, the root disk and each drive of the virtual machines have a
//     size that Incus can read, such as "4GiB", and the root disk has 50GiB or
//     more.
//
// Validate looks at neither the sections of the modules nor the hardware of the
// nodes. Each module judges its own section.
//
// [Parse] and [Load] return only a valid topology, so call Validate after you
// change a topology in code. A Topology that code builds without Parse has none
// of the defaults, so Validate refuses it until its Virtual has a number of
// CPUs, a memory size and a root size.
func (t *Topology) Validate() error {
	if t.Name == "" {
		return errors.New("topology: the name is empty")
	}

	seen := map[string]bool{}
	for _, n := range t.Nodes {
		if n.Name == "" {
			return errors.New("topology: a node has no name")
		}

		if seen[n.Name] {
			return fmt.Errorf("topology: the node %s is listed twice", n.Name)
		}

		seen[n.Name] = true

		for _, d := range n.Drives {
			err := validateDrive(n.Name, d.Name)
			if err != nil {
				return err
			}
		}
	}

	err := t.validateAddresses()
	if err != nil {
		return err
	}

	return t.Virtual.validate()
}

func (t *Topology) validateAddresses() error {
	var with, without string

	at := map[string]string{} // endpoint to node

	for _, n := range t.Nodes {
		if n.Address == "" {
			without = cmp.Or(without, n.Name)

			continue
		}

		with = cmp.Or(with, n.Name)

		err := validateAddress(n.Name, n.Address)
		if err != nil {
			return err
		}

		other, taken := at[n.Endpoint()]
		if taken {
			return fmt.Errorf("topology: %s and %s have the same address %s", other, n.Name, n.Endpoint())
		}

		at[n.Endpoint()] = n.Name
	}

	if with != "" && without != "" {
		return fmt.Errorf("topology: %s has no address and %s has one, a topology addresses every node or none", without, with)
	}

	return nil
}

func validateAddress(node, address string) error {
	host, port := splitAddress(address)
	_, err := netip.ParseAddr(host)

	// JoinHostPort puts an IPv6 address in brackets.
	bracketed := strings.TrimSuffix(net.JoinHostPort(host, ""), ":")
	whole := address == host || address == bracketed || port != "" && address == net.JoinHostPort(host, port)

	if !whole || err != nil && !hostName.MatchString(host) {
		return fmt.Errorf("topology: node %s: the address %q isn't a host or host:port, whose host is an IP address or a host name", node, address)
	}

	if port == "" {
		return nil
	}

	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 {
		return fmt.Errorf("topology: node %s: the address %q has a port that isn't a number from 1 to 65535", node, address)
	}

	return nil
}

func validateDrive(node, name string) error {
	if reservedDrives[name] {
		return fmt.Errorf("topology: node %s: the drive name %q is reserved for a machine's own device", node, name)
	}

	if len(name) > 30 {
		return fmt.Errorf("topology: node %s: the drive name %q is longer than 30 characters", node, name)
	}

	if !driveName.MatchString(name) {
		return fmt.Errorf("topology: node %s: the drive name %q must be letters and digits", node, name)
	}

	return nil
}

func (v Virtual) validate() error {
	if v.CPU < 1 {
		return fmt.Errorf("topology: virtual cpu %d is below 1", v.CPU)
	}

	_, err := units.ParseByteSizeString(v.Memory)
	if err != nil {
		return fmt.Errorf("topology: virtual memory %q: %w", v.Memory, err)
	}

	root, err := units.ParseByteSizeString(v.Root)
	if err != nil {
		return fmt.Errorf("topology: virtual root %q: %w", v.Root, err)
	}

	if root < minimumRoot {
		return fmt.Errorf("topology: virtual root %s is below 50GiB, the smallest disk IncusOS installs on", v.Root)
	}

	for name, size := range v.Drives {
		_, err := units.ParseByteSizeString(size)
		if err != nil {
			return fmt.Errorf("topology: virtual drive %s size %q: %w", name, size, err)
		}
	}

	return nil
}

func (t *Topology) applyDefaults() {
	if t.Timezone == "" {
		t.Timezone = defaultTimezone
	}

	if t.Virtual.CPU == 0 {
		t.Virtual.CPU = defaultCPU
	}

	if t.Virtual.Memory == "" {
		t.Virtual.Memory = defaultMemory
	}

	if t.Virtual.Root == "" {
		t.Virtual.Root = defaultRoot
	}
}
