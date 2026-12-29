// Package env holds environments: virtual clusters whose state lives on their Incus project.
package env

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/lxc/incus/v7/shared/api"
	"github.com/lxc/incus/v7/shared/tls"

	"hosaka.cc/virga/substrate"
	"hosaka.cc/virga/topology"
)

// EmptySnapshot is the snapshot of a machine before anything is installed.
const EmptySnapshot = "empty"

// Schema is the version of the keys this Virga writes and reads, the environment's user.virga.schema.
const Schema = "1"

const (
	keySchema      = "user.virga.schema"
	keyID          = "user.virga.id"
	keyTopology    = "user.virga.topology"
	keyRelease     = "user.virga.release"
	keySubnet      = "user.virga.subnet"
	keyHost        = "user.virga.host"
	keyCertificate = "user.virga.client.certificate"
	keyKey         = "user.virga.client.key"
	keyFrom        = "user.virga.from"
)

// Spec is what an environment is created from.
type Spec struct {
	// Name is the environment's name, the topology's name when empty.
	Name string

	Topology *topology.Topology

	// Release is the pinned release, resolved by the caller.
	Release string

	Settings Settings

	// Command takes the environment's lock as soon as its project exists, no lock when empty.
	Command string

	// From is the directory the environment is created from, "" when it isn't told.
	From string
}

// Env is an environment, rebuilt from its project's keys.
type Env struct {
	Name, ID, Release string
	From              string // Spec.From
	Topology          *topology.Topology
	Subnet            netip.Prefix
	Settings          Settings

	// ClientCertificate is the PEM certificate the nodes trust.
	ClientCertificate []byte

	// ClientKey is the PEM key of ClientCertificate.
	ClientKey []byte

	Project *substrate.Project

	// Holder is who held the lock when Open read it, nil when it was free.
	Holder *Holder
}

// Summary is what List reads of an environment.
type Summary struct {
	Name    string `json:"name"`
	Release string `json:"release"`
	Schema  string `json:"schema"`
	Subnet  string `json:"subnet"`
	Nodes   int    `json:"nodes"`

	Machines int        `json:"machines"`
	Running  int        `json:"running"` // how many of Machines aren't stopped
	Created  *time.Time `json:"created"` // the oldest machine's, nil with none
	From     string     `json:"from"`    // the directory it was created from, "" when it isn't recorded
	Use      *Use       `json:"use"`     // nil when none is recorded, or one Virga can't read

	// Holder is who holds the lock, nil when it's free.
	Holder *Holder `json:"lock"`
}

// Create makes an environment's project, bridge and machines, each with its empty snapshot. A failure in the bridge or the machines deletes what it made.
func Create(h *substrate.Host, s Spec) (*Env, error) {
	if s.Topology == nil || s.Release == "" {
		return nil, errors.New("an environment needs a topology and a release")
	}

	err := CheckTopology(s.Topology)
	if err != nil {
		return nil, err
	}

	e := &Env{Name: s.Name, Release: s.Release, Topology: s.Topology, Settings: s.Settings, From: s.From}
	if e.Name == "" {
		e.Name = s.Topology.Name
	}

	err = CheckName(e.Name)
	if err != nil {
		return nil, err
	}

	err = CheckFree(h, e.Name)
	if err != nil {
		return nil, err
	}

	e.Settings.Pool, _, err = h.EnsurePool(s.Settings.Pool)
	if err != nil {
		return nil, err
	}

	e.Subnet, err = h.FreeSubnet()
	if err != nil {
		return nil, err
	}

	e.ClientCertificate, e.ClientKey, err = tls.GenerateMemCert(true, false)
	if err != nil {
		return nil, fmt.Errorf("generating the client certificate: %w", err)
	}

	e.ID, err = randomID()
	if err != nil {
		return nil, err
	}

	keys, err := e.keys()
	if err != nil {
		return nil, err
	}

	// A project that already exists isn't this call's to delete, so cleanup starts once it's made.
	e.Project, err = h.CreateProject(ProjectName(e.Name), keys)
	if errors.Is(err, substrate.ErrProjectExists) {
		return nil, taken(e.Name)
	}

	if err != nil {
		return nil, err
	}

	// A lock that fails may be another process's, so the project is left to it.
	if s.Command != "" {
		_, err = e.Lock(s.Command)
		if err != nil {
			return nil, err
		}
	}

	err = e.build(h)
	if err != nil {
		_, deleteErr := Delete(h, e.Name)

		return nil, errors.Join(err, deleteErr)
	}

	return e, nil
}

func (e *Env) build(h *substrate.Host) error {
	err := h.ClaimSubnet(e.createBridge)
	if err != nil {
		return err
	}

	for _, n := range e.Topology.Nodes {
		drives := make([]substrate.DriveSpec, 0, len(n.Drives))
		for _, d := range n.Drives {
			drives = append(drives, substrate.DriveSpec{Name: d.Name, Size: e.Topology.DriveSize(d.Name)})
		}

		m, err := e.Project.CreateMachine(substrate.MachineSpec{
			Name:       n.Name,
			CPU:        e.Topology.Virtual.CPU,
			Memory:     e.Topology.Virtual.Memory,
			SecureBoot: e.Settings.SecureBoot,
			Pool:       e.Settings.Pool,
			RootSize:   e.Topology.Virtual.Root,
			Bridge:     BridgeName(e.Name),
			MAC:        e.MAC(n.Name),
			Drives:     drives,
		})
		if err != nil {
			return err
		}

		err = m.Snapshot(EmptySnapshot)
		if err != nil {
			return err
		}
	}

	return nil
}

// createBridge creates the environment's bridge on subnet, which the project's key then holds.
func (e *Env) createBridge(subnet netip.Prefix) error {
	if subnet != e.Subnet {
		err := e.Project.SetKeys(map[string]string{keySubnet: subnet.String()})
		if err != nil {
			return err
		}

		e.Subnet = subnet
	}

	return e.Project.CreateBridge(substrate.Bridge{
		Name:     BridgeName(e.Name),
		Gateway:  netip.PrefixFrom(e.Gateway(), e.Subnet.Bits()),
		DHCPFrom: e.host(129),
		DHCPTo:   e.host(254),
	})
}

func (e *Env) keys() (map[string]string, error) {
	top, err := e.Topology.YAML()
	if err != nil {
		return nil, err
	}

	host, err := json.Marshal(e.Settings)
	if err != nil {
		return nil, err
	}

	return map[string]string{
		keySchema:      Schema,
		keyID:          e.ID,
		keyTopology:    string(top),
		keyRelease:     e.Release,
		keySubnet:      e.Subnet.String(),
		keyHost:        string(host),
		keyCertificate: string(e.ClientCertificate),
		keyKey:         string(e.ClientKey),
		keyFrom:        e.From,
	}, nil
}

// Open rebuilds an environment from its project's keys.
func Open(h *substrate.Host, name string) (*Env, error) {
	p, err := openProject(h, name)
	if err != nil {
		return nil, err
	}

	keys, err := p.Keys()
	if err != nil {
		return nil, err
	}

	if keys[keySchema] != Schema {
		return nil, &refusal{fmt.Sprintf("environment %s is from another version of Virga, which stored its data in the schema %s, and this one reads the schema %s. Delete the environment with virga env delete %s and create it again", name, keys[keySchema], Schema, name), ErrSchema}
	}

	e := &Env{
		Name:              name,
		ID:                keys[keyID],
		Release:           keys[keyRelease],
		From:              keys[keyFrom],
		ClientCertificate: []byte(keys[keyCertificate]),
		ClientKey:         []byte(keys[keyKey]),
		Project:           p,
	}

	e.Topology, err = topology.Parse([]byte(keys[keyTopology]))
	if err != nil {
		return nil, fmt.Errorf("environment %s: %s: %w", name, keyTopology, err)
	}

	e.Subnet, err = netip.ParsePrefix(keys[keySubnet])
	if err != nil {
		return nil, fmt.Errorf("environment %s: %s: %w", name, keySubnet, err)
	}

	err = json.Unmarshal([]byte(keys[keyHost]), &e.Settings)
	if err != nil {
		return nil, fmt.Errorf("environment %s: %s: %w", name, keyHost, err)
	}

	e.Holder, err = lockHolder(p)
	if err != nil {
		return nil, err
	}

	return e, nil
}

// Exists is whether the environment's project is on the host. A project of its name that Virga didn't make is an error.
func Exists(h *substrate.Host, name string) (bool, error) {
	_, err := openProject(h, name)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}

	return err == nil, err
}

// CheckFree refuses with ErrExists when the host has an environment of the name.
func CheckFree(h *substrate.Host, name string) error {
	exists, err := Exists(h, name)
	if err != nil {
		return err
	}

	if exists {
		return taken(name)
	}

	return nil
}

// taken is the refusal of a name an environment has, ErrExists.
func taken(name string) error {
	return &refusal{fmt.Sprintf("environment %s already exists. Delete it with virga env delete %s, or give another name", name, name), ErrExists}
}

// openProject opens the environment's project, refusing with ErrNotFound when the host has none of its name.
func openProject(h *substrate.Host, name string) (*substrate.Project, error) {
	p, err := h.OpenProject(ProjectName(name))
	if api.StatusErrorCheck(err, http.StatusNotFound) {
		return nil, &refusal{fmt.Sprintf("environment %s doesn't exist. Create it with virga env create %s, or see the environments there are with virga env list", name, name), ErrNotFound}
	}

	return p, err
}

// Delete takes an environment's lock, then deletes it and everything in it but the pool. takenFrom is the dead holder whose lock it took, even when the delete fails.
func Delete(h *substrate.Host, name string) (takenFrom *Holder, err error) {
	p, err := openProject(h, name)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	takenFrom, err = lock(p, name, "delete")
	if err != nil {
		return nil, err
	}

	return takenFrom, h.DeleteProject(p.Name())
}

// List reads the environments on the host by name, from their keys, their machines and their lock, so it lists one Open would refuse.
func List(h *substrate.Host) ([]Summary, error) {
	projects, err := h.Projects()
	if err != nil {
		return nil, err
	}

	list := []Summary{}

	for _, p := range projects {
		name, ok := strings.CutPrefix(p.Name(), ProjectName(""))
		if !ok {
			continue
		}

		keys, err := p.Keys()
		if api.StatusErrorCheck(err, http.StatusNotFound) {
			continue
		}

		if err != nil {
			return nil, err
		}

		s := Summary{Name: name, Release: keys[keyRelease], Schema: keys[keySchema], Subnet: keys[keySubnet], From: keys[keyFrom]}

		// A topology of another schema may not parse, and its count of nodes is unknown.
		top, err := topology.Parse([]byte(keys[keyTopology]))
		if err == nil {
			s.Nodes = len(top.Nodes)
		}

		s.Use, _ = parseUse(keys[keyUse])

		machines, err := p.Machines()
		if api.StatusErrorCheck(err, http.StatusNotFound) {
			continue
		}

		if err != nil {
			return nil, err
		}

		s.addMachines(machines)

		s.Holder, err = lockHolder(p)
		if err != nil {
			return nil, err
		}

		list = append(list, s)
	}

	slices.SortFunc(list, func(a, b Summary) int { return strings.Compare(a.Name, b.Name) })

	return list, nil
}

// addMachines counts the environment's machines and takes its age from the oldest.
func (s *Summary) addMachines(machines []substrate.MachineSummary) {
	s.Machines = len(machines)

	for _, m := range machines {
		if m.Running {
			s.Running++
		}

		if s.Created == nil || m.Created.Before(*s.Created) {
			s.Created = &m.Created
		}
	}
}

// Machine is the node's machine.
func (e *Env) Machine(node string) *substrate.Machine {
	return e.Project.Machine(node)
}

func randomID() (string, error) {
	b := make([]byte, 8)

	_, err := rand.Read(b)
	if err != nil {
		return "", err
	}

	return hex.EncodeToString(b), nil
}
