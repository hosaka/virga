// Package env holds environments: virtual clusters whose state lives on their Incus project.
package env

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"

	"github.com/lxc/incus/v7/shared/tls"

	"hosaka.cc/virga/substrate"
	"hosaka.cc/virga/topology"
)

// EmptySnapshot is the snapshot of a machine before anything is installed.
const EmptySnapshot = "empty"

const (
	schemaVersion = "1"

	keySchema      = "user.virga.schema"
	keyID          = "user.virga.id"
	keyTopology    = "user.virga.topology"
	keyRelease     = "user.virga.release"
	keySubnet      = "user.virga.subnet"
	keyHost        = "user.virga.host"
	keyCertificate = "user.virga.client.certificate"
	keyKey         = "user.virga.client.key"
)

// Spec is what an environment is created from.
type Spec struct {
	// Name is the environment's name, the topology's name when empty.
	Name string

	Topology *topology.Topology

	// Release is the pinned release, resolved by the caller.
	Release string

	Settings Settings
}

// Env is an environment, rebuilt from its project's keys.
type Env struct {
	Name, ID, Release string
	Topology          *topology.Topology
	Subnet            netip.Prefix
	Settings          Settings

	// ClientCertificate is the PEM certificate the nodes trust.
	ClientCertificate []byte

	// ClientKey is the PEM key of ClientCertificate.
	ClientKey []byte

	Project *substrate.Project
}

// Create makes an environment's project, bridge and machines, each with its empty snapshot. A failure deletes what it made.
func Create(h *substrate.Host, s Spec) (*Env, error) {
	if s.Topology == nil || s.Release == "" {
		return nil, errors.New("an environment needs a topology and a release")
	}

	err := CheckTopology(s.Topology)
	if err != nil {
		return nil, err
	}

	e := &Env{Name: s.Name, Release: s.Release, Topology: s.Topology, Settings: s.Settings}
	if e.Name == "" {
		e.Name = s.Topology.Name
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
	if err != nil {
		return nil, err
	}

	err = e.build()
	if err != nil {
		return nil, errors.Join(err, Delete(h, e.Name))
	}

	return e, nil
}

func (e *Env) build() error {
	err := e.Project.CreateBridge(substrate.Bridge{
		Name:     BridgeName(e.Name),
		Gateway:  netip.PrefixFrom(e.Gateway(), e.Subnet.Bits()),
		DHCPFrom: e.host(129),
		DHCPTo:   e.host(254),
	})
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
		keySchema:      schemaVersion,
		keyID:          e.ID,
		keyTopology:    string(top),
		keyRelease:     e.Release,
		keySubnet:      e.Subnet.String(),
		keyHost:        string(host),
		keyCertificate: string(e.ClientCertificate),
		keyKey:         string(e.ClientKey),
	}, nil
}

// Open rebuilds an environment from its project's keys.
func Open(h *substrate.Host, name string) (*Env, error) {
	p, err := h.OpenProject(ProjectName(name))
	if err != nil {
		return nil, err
	}

	keys, err := p.Keys()
	if err != nil {
		return nil, err
	}

	e := &Env{
		Name:              name,
		ID:                keys[keyID],
		Release:           keys[keyRelease],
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

	return e, nil
}

// Delete deletes an environment and everything in it. It never deletes the pool.
func Delete(h *substrate.Host, name string) error {
	return h.DeleteProject(ProjectName(name))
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
