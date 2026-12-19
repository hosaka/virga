// Package topology describes a cluster: its nodes, their drives and the virtual machines that stand in for them.
package topology

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"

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

	// IncusOS refuses to install on a smaller disk.
	minimumRoot = 50 * 1024 * 1024 * 1024
)

var driveName = regexp.MustCompile(`^[A-Za-z0-9]{1,30}$`)

// Device names a machine already uses, so no drive may take them.
var reservedDrives = map[string]bool{"root": true, "vtpm": true, "eth0": true, "install": true, "seed": true}

// Topology is the one description of a cluster.
type Topology struct {
	Name     string         `json:"name" yaml:"name"`
	Release  string         `json:"release" yaml:"release"`
	Domain   string         `json:"domain" yaml:"domain"`
	Timezone string         `json:"timezone" yaml:"timezone"`
	Nodes    []Node         `json:"nodes" yaml:"nodes"`
	Virtual  Virtual        `json:"virtual" yaml:"virtual"`
	Modules  map[string]any `json:"modules,omitempty" yaml:"modules,omitempty"`
}

// Node is one machine of the cluster.
type Node struct {
	Name     string   `json:"name" yaml:"name"`
	Drives   []Drive  `json:"drives,omitempty" yaml:"drives,omitempty"`
	Hardware Hardware `json:"hardware,omitempty" yaml:"hardware,omitempty"`
}

// Drive is a data drive, named the same on every node that has it.
type Drive struct {
	Name string `json:"name" yaml:"name"`
	ID   string `json:"id,omitempty" yaml:"id,omitempty"`
}

// Hardware holds IncusOS's own seeds for a real node.
type Hardware struct {
	Install *seed.Install `json:"install,omitempty" yaml:"install,omitempty"`
	Network *seed.Network `json:"network,omitempty" yaml:"network,omitempty"`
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
		return nil, fmt.Errorf("topology: %w", err)
	}

	t.applyDefaults()

	err = t.Validate()
	if err != nil {
		return nil, err
	}

	return t, nil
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
			return fmt.Errorf("topology %s has a section for module %s, which this binary doesn't have", t.Name, module)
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

	return t.Virtual.validate()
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
