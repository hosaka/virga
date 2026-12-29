// Package env has the environments of Virga. An environment is a virtual
// cluster that Virga builds for tests. It has a virtual machine for each node
// of a topology and a test network, on the Incus server that the Incus client
// has as the remote virga.
//
// An environment is the Incus project virga-<name> on that server. The project
// has the machines, and its configuration keys under user.virga. have what
// Virga stores about the environment: the topology, the release, the subnet of
// the test network, the layers and the documents that the modules keep. [Open]
// reads an [Env] from those keys.
//
// # What a module author does with it
//
// A module doesn't import this package. You meet [Env] in a scenario, which is
// a Go test in your virga/ directory. There, the Env method of
// [hosaka.cc/virga/harness.Cluster] returns the environment of the test's
// cluster. With it, a scenario can do three things:
//
//   - Make the target of the cluster with [hosaka.cc/virga/runtime.ForEnv], and
//     connect to the Incus API through the target as a module does.
//   - Read where the cluster is, from the fields Name, Topology and Subnet and
//     from the methods [Env.Gateway], [Env.NodeAddress] and [Env.MAC].
//   - Get the virtual machine of a node with [Env.Machine], for example to run
//     a command on the node.
//
// Start reading at [Env].
//
// # What Virga calls
//
// Every other name is for Virga's own commands and for the harness that runs a
// scenario:
//
//   - [Create], [Open], [List] and [Delete] make, read and delete environments.
//   - [Env.Lock] and [Env.Unlock] stop two processes from changing one
//     environment at the same time.
//   - [Env.Snapshot], [Env.Restore], [Env.Taken] and [Env.Restored] save a
//     layer and go back to one. A layer is the saved state of the whole
//     environment at one point of its build.
//   - [Env.SetLost], [Env.SetUse] and [Env.Pause] record what happened to the
//     cluster.
//
// A scenario doesn't call these. The harness takes the lock when the test
// starts and holds it until the test ends, and it records what the test does to
// the cluster.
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

// EmptySnapshot is the name of the snapshot that [Create] takes of every
// machine, before anything is installed on it. It is also the name of the
// lowest layer, which is this state, and [SnapshotName] returns it for that
// layer.
const EmptySnapshot = "empty"

// Schema is the version of the data that this version of Virga stores on the
// project of an environment. [Create] writes it. If an environment has another
// schema, [Open] refuses it with an error that wraps [ErrSchema].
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

// Spec says what [Create] creates an environment from.
type Spec struct {
	// Name is the name of the environment. If it is "", the environment
	// gets the name of Topology.
	Name string

	// Topology describes the cluster. Create makes a machine for each of
	// its nodes, with the drives of the node. It can't be nil.
	Topology *topology.Topology

	// Release is the version of IncusOS that Virga installs on the nodes
	// later. Create stores it and installs nothing. It can't be "".
	Release string

	// Settings are the storage pool and the Secure Boot setting of the
	// machines.
	Settings Settings

	// Command names what the calling process does, such as "virga env
	// create". If it isn't "", Create takes the lock of the environment
	// under this name as soon as the project exists, and the environment is
	// locked when Create returns. If it is "", Create takes no lock.
	Command string

	// From is the directory that the environment is created from, such as
	// the root of your repository. Create stores it, and virga env list
	// shows it. It is "" when the caller doesn't say.
	From string
}

// Env is one environment, as [Open] read it from its project or as [Create]
// made it.
//
// The fields are a copy from that moment. They don't change when another
// process changes the environment, so open the environment again to see such a
// change. The methods that read what Virga stores, such as [Env.Lost] and
// [Env.Layer], ask the Incus server on each call.
//
// The methods reach the Incus server of the environment and never a node.
// [Env.Gateway], [Env.NodeAddress], [Env.MAC] and [Env.Machine] send no request
// at all.
type Env struct {
	// Name is the name of the environment. ID is the random identifier that
	// Create gave it, which is 16 hexadecimal digits. An environment that
	// is deleted and created again under the same name gets another ID.
	// Release is the version of IncusOS that Virga installs on the nodes.
	Name, ID, Release string

	// From is the directory that the environment was created from, as the
	// From of Spec gave it. It is "" when the project stores none.
	From string

	// Topology is the description of the cluster that the environment was
	// created from. Each of its nodes has a machine.
	Topology *topology.Topology

	// Subnet is the subnet of the test network, such as 10.171.0.0/24. The
	// bridge has its first address, and the nodes have the addresses from
	// .11 on.
	Subnet netip.Prefix

	// Settings are the storage pool and the Secure Boot setting that the
	// machines were created with.
	Settings Settings

	// ClientCertificate is the certificate that Virga presents to the
	// nodes, as PEM. Create makes it, and the install of a node tells the
	// node to trust it.
	ClientCertificate []byte

	// ClientKey is the private key of ClientCertificate, as PEM.
	ClientKey []byte

	// Project is the Incus project of the environment, on the server behind
	// the remote virga. It has the machines and the keys that Virga stores.
	Project *substrate.Project

	// Holder is the process that held the lock of the environment when Open
	// read it. It is nil when the lock was free. Create and Lock don't set
	// it.
	Holder *Holder
}

// Summary is what [List] reads about one environment.
type Summary struct {
	// Name is the name of the environment.
	Name string `json:"name"`

	// Release is the version of IncusOS that Virga installs on the nodes.
	Release string `json:"release"`

	// Schema is the version of the data that the project stores. If it
	// isn't the constant Schema, Open refuses the environment.
	Schema string `json:"schema"`

	// Subnet is the subnet of the test network as text, such as
	// "10.171.0.0/24".
	Subnet string `json:"subnet"`

	// Nodes is the number of nodes in the topology. It is 0 when List can't
	// parse the stored topology.
	Nodes int `json:"nodes"`

	// Machines is the number of instances in the project.
	Machines int `json:"machines"`

	// Running is how many of Machines aren't stopped. Each of them takes
	// its memory on the server.
	Running int `json:"running"`

	// Created is when the oldest machine was created. It is nil when the
	// project has no machine.
	Created *time.Time `json:"created"`

	// From is the directory that the environment was created from. It is ""
	// when the project stores none.
	From string `json:"from"`

	// Use says who last used the cluster. It is nil when the project stores
	// no use, and when List can't parse the stored one.
	Use *Use `json:"use"`

	// Holder is the process that holds the lock. It is nil when the lock is
	// free.
	Holder *Holder `json:"lock"`
}

// Create makes a new environment on h from s and returns it. It makes the
// project virga-<name> with the stored keys, the bridge of the test network,
// and a stopped virtual machine for each node of the topology with the drives
// of the node. Then it takes the snapshot [EmptySnapshot] of every machine. It
// installs nothing and starts no machine.
//
// Create picks what s doesn't say: a free subnet for the test network, a new
// client certificate and a new ID. If the Pool of s.Settings is "", it uses
// Virga's own storage pool and creates the pool when h doesn't have it. The
// Settings of the result name the pool that it used.
//
// Create returns an error before it changes anything when s has no topology or
// no release, when [CheckTopology] or [CheckName] refuses the topology or the
// name, and when h has an environment of the name already. That last error
// wraps [ErrExists]. If the bridge or a machine fails after the project is
// there, Create deletes the project with all that it made and returns the
// error.
//
// If s.Command isn't "", the environment is locked for this process when Create
// returns, and the caller releases the lock with [Env.Unlock]. If Create can't
// take that lock, it returns the error and leaves the project, because the
// project can be another process's.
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

// Open reads the environment name from its project on h and returns it. It
// takes no lock and changes nothing. The Holder of the result says who held the
// lock at that moment.
//
// The error wraps [ErrNotFound] when h has no environment of the name. It wraps
// [ErrSchema] when another version of Virga stored the environment in a schema
// that this version can't read. The text of each error says what to do. Open
// also returns an error for a project virga-<name> that Virga didn't make, and
// for a stored key that it can't parse.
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

// Exists reports whether h has an environment of the name, which is the case
// when h has the project virga-<name>. It doesn't read what the project stores,
// so it reports true for an environment that [Open] refuses with [ErrSchema]. A
// project of that name that Virga didn't make is an error.
func Exists(h *substrate.Host, name string) (bool, error) {
	_, err := openProject(h, name)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}

	return err == nil, err
}

// CheckFree returns nil when h has no environment of the name, so that [Create]
// can use the name. If h has one, the error wraps [ErrExists], and its text
// says how to delete the environment.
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

// Delete deletes the environment name from h with everything in it: its
// machines with their volumes and snapshots, the bridge of its test network and
// its project. The storage pool stays. If h has no environment of the name,
// Delete does nothing and returns nil.
//
// Delete takes the lock of the environment first. If another process holds the
// lock, the error wraps [ErrLocked] and nothing is deleted. If a process of
// this host held the lock and is gone, Delete takes the lock over and returns
// that holder as takenFrom, also when the delete fails after that. In every
// other case takenFrom is nil.
//
// Delete doesn't read what the project stores, so it also deletes an
// environment that [Open] refuses with [ErrSchema].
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

// List returns a [Summary] of every environment on h, in the order of their
// names. It returns an empty list, and not nil, when h has none.
//
// List reads the stored keys, the machines and the lock of each environment,
// and it doesn't judge the schema. So it also lists an environment that [Open]
// refuses with [ErrSchema]. It leaves out an environment that another process
// deletes during the read.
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

// Machine returns the virtual machine of node. The machine has the name of the
// node. Machine sends no request and doesn't make sure that the project has the
// machine. If the project has no machine of that name, the requests of the
// result fail.
//
// A scenario can run a command on a node through the result. Here c is the
// [hosaka.cc/virga/harness.Cluster] of the test:
//
//	out, err := c.Env().Machine(node).Exec(ctx, "cat", "/etc/os-release")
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
