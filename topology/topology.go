// Package topology describes a cluster: its nodes, their drives and the virtual machines that stand in for them.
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

// Topology is the one description of a cluster.
type Topology struct {
	Name     string         `json:"name" yaml:"name"`
	Release  string         `json:"release" yaml:"release,omitempty"`
	Domain   string         `json:"domain" yaml:"domain"`
	Timezone string         `json:"timezone" yaml:"timezone"`
	Nodes    []Node         `json:"nodes" yaml:"nodes"`
	Virtual  Virtual        `json:"virtual" yaml:"virtual"`
	Modules  map[string]any `json:"modules,omitempty" yaml:"modules,omitempty"`
}

// Node is one machine of the cluster.
type Node struct {
	Name     string   `json:"name" yaml:"name"`
	Address  string   `json:"address,omitempty" yaml:"address,omitempty"` // host or host:port, empty for a virtual node
	Drives   []Drive  `json:"drives,omitempty" yaml:"drives,omitempty"`
	Hardware Hardware `json:"hardware,omitzero" yaml:"hardware,omitempty"`
}

// Drive is a data drive, named the same on every node that has it.
type Drive struct {
	Name string `json:"name" yaml:"name"`
	ID   string `json:"id,omitempty" yaml:"id,omitempty"`
}

// Hardware holds IncusOS's own seeds for a real node.
type Hardware struct {
	Install      *seed.Install      `json:"install,omitempty" yaml:"install,omitempty"`
	Network      *seed.Network      `json:"network,omitempty" yaml:"network,omitempty"`
	Update       *seed.Update       `json:"update,omitempty" yaml:"update,omitempty"`
	Provider     *seed.Provider     `json:"provider,omitempty" yaml:"provider,omitempty"`
	Services     *seed.Services     `json:"services,omitempty" yaml:"services,omitempty"`
	Applications *seed.Applications `json:"applications,omitempty" yaml:"applications,omitempty"`
}

// Virtual sizes the virtual machines of a virtual cluster.
type Virtual struct {
	CPU    int               `json:"cpu" yaml:"cpu"`
	Memory string            `json:"memory" yaml:"memory"`
	Root   string            `json:"root" yaml:"root"`
	Drives map[string]string `json:"drives,omitempty" yaml:"drives,omitempty"`
}

// Parse reads a topology from YAML, applies the defaults and validates it.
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

// MustParse is Parse for a topology the program carries, and panics on one Parse refuses.
func MustParse(data []byte) *Topology {
	t, err := Parse(data)
	if err != nil {
		panic(err)
	}

	return t
}

// Load reads a topology from a file.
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

// YAML writes the topology as YAML.
func (t *Topology) YAML() ([]byte, error) {
	return yaml.Marshal(t)
}

// Endpoint is the host:port of the node's Incus, empty for a node with no address.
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

// Real is whether the topology describes real hardware, every node of it addressed.
func (t *Topology) Real() bool {
	return len(t.Nodes) > 0 && !slices.ContainsFunc(t.Nodes, func(n Node) bool { return n.Address == "" })
}

// WithoutHardware is a deep copy of the topology with no node's hardware.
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

// VirtualDriveID is where a drive of a virtual node is, by its device's name.
func VirtualDriveID(d Drive) string {
	return "/dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_incus_" + d.Name
}

// DriveSize is the size of a drive's virtual volume.
func (t *Topology) DriveSize(drive string) string {
	size, ok := t.Virtual.Drives[drive]
	if !ok || size == "" {
		return defaultDriveSize
	}

	return size
}

// Section decodes the section of a module into out. found is false when the topology has none.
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

// CheckModules refuses a section whose module isn't among names.
func (t *Topology) CheckModules(names []string) error {
	for _, module := range slices.Sorted(maps.Keys(t.Modules)) {
		if !slices.Contains(names, module) {
			return fmt.Errorf("topology %s has a section for module %s, which isn't loaded. Import the module in virga/main.go, add it to Modules there and run go mod tidy in virga/", t.Name, module)
		}
	}

	return nil
}

// Validate checks the topology.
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
