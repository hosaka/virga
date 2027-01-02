// Package module has the interface that every module of Virga implements, and
// the target that a module reaches its cluster through.
//
// A module is a Go type that adds one kind of work to Virga. Most modules own
// one part of the model. The model is the state of one cluster as Virga read it
// at one moment. Such a module reads its part from the cluster, reads the same
// part back from a saved model, and names the checks that judge the part.
//
// To write a module, implement [Module] on a type of your own and add a value
// of that type to the Modules of your [hosaka.cc/virga.Setup]. Read [Module]
// first, then [Observer], and then [Target].
//
// # What a module can add
//
// A module can implement more interfaces than [Module]. Virga looks for each of
// them on every module that it loads:
//
//   - [Observer] reads the module's part of the model from the cluster.
//   - [Checker] names the checks that judge a model.
//   - [Diagnoser] says why a node fails, when a wait of an operation runs out
//     of time.
//   - [StatusColumns] adds columns to the table that virga status prints.
//   - [StatusOwner] gives the module a status of its own.
//   - [Differ] adds lines to virga status for differences that fail nothing.
//   - [Seeder] adds IncusOS applications to the install of a node.
//   - [ExecDescriber] says that the module runs commands in instances when it
//     reads the cluster.
//   - [hosaka.cc/virga/op.Owner] gives the module operations, which become
//     commands such as virga cluster join.
//
// # The target
//
// A module gets a [Target] wherever it talks to the cluster: in
// [Observer.Observe], in [Diagnoser.Diagnose] and in each step of a plan. The
// target knows where the nodes are and which certificates the connections use,
// so the same code works on a virtual cluster and on a real one.
//
// [Target.Cluster] connects to the Incus API of the cluster, and [Target.Incus]
// to the Incus API of one server. [Target.HTTPClient] makes a client for any
// other HTTP request. [Target.To] gives the target for requests to the address
// of one node.
//
// # What Virga calls
//
// Virga itself calls [Observe], [Order], [Codec], [ChecksOf], [SeedsOf] and
// [DifferencesOf] with the modules that it loaded. A test calls [Codec] too, to
// read a saved model.
package module

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/topology"
)

// Module is the interface that every module implements. It has only what Virga
// needs to know about each module that it loads.
//
// What a module does is in optional interfaces. Implement the ones that your
// module needs, and Virga finds them on the module. This package has
// [Observer], [Checker], [Diagnoser], [StatusColumns], [StatusOwner], [Differ],
// [ExecDescriber] and [Seeder]. Other packages have more, such as
// [hosaka.cc/virga/op.Owner] for operations.
type Module interface {
	// Name returns the name of the module. The name is the key of the
	// module's part in the model, the word after virga in the module's
	// commands, and the key of the module's section in a topology.
	//
	// The name can't be empty or "core", and it can't be the name of one of
	// Virga's own commands, such as status or env. Two loaded modules can't
	// have the same name.
	Name() string

	// Reads returns the names of the modules whose parts this module reads,
	// or nil when it reads none. Name every module whose part your code
	// reads, in Observe, in a check or in a plan.
	//
	// Virga observes those modules before this one, so the parts that they
	// have are in the model when Observe runs. Virga refuses to start when
	// one of the names isn't the name of a loaded module, and when the
	// names form a cycle.
	Reads() []string
}

// Observer is a module that owns a part of the model. It reads the part from
// the cluster, and it reads the part back from a saved model. A module that
// isn't an Observer has no part, and a saved model has no key for it.
//
// Assert in your package that your type is an Observer:
//
//	var _ module.Observer = Module{}
//
// Without that line, a method with a wrong signature still compiles, and Virga
// takes the module for one that isn't an Observer.
type Observer interface {
	// Observe reads the module's part from the cluster and returns it.
	// Virga puts the part into the model under the module's name.
	//
	// t is the target to reach the cluster through. It is a copy that Virga
	// made for this observation, so use it for every request and don't keep
	// it. In the copy, Virga notes each server that took a request and
	// didn't answer in time, and a later request to that server fails at
	// once.
	//
	// c is the model so far. It has the core, which is the nodes, the
	// server and the members, and it has the parts of the modules that come
	// before this one. kept is the document that the module kept about this
	// cluster in an earlier operation, with Keep of plan.Action. It is nil
	// when the module kept none.
	//
	// The part must encode to JSON, and DecodePart must return the same
	// type from that JSON.
	//
	// Observe must change nothing on the cluster and send GET requests
	// only, because the help of each command that reads the cluster
	// promises that. A module that must do more, such as run a command in
	// an instance, also implements ExecDescriber.
	//
	// If Observe returns an error, the whole observation fails and the
	// command gets no model. So when one node or one service doesn't
	// answer, put the reason into the part, for example with WhyUnread, and
	// let a check report it. Return an error when there is no part to
	// return, for example because ctx ended.
	Observe(ctx context.Context, t *Target, c *model.Cluster, kept json.RawMessage) (part any, err error)

	// DecodePart reads the module's part from data, which is the JSON that
	// a saved model has under the module's name. It returns a value of the
	// same type as Observe, so that the code that reads the part works on a
	// saved model too.
	//
	// Decode with model.UnmarshalStrict. It refuses a field that the type
	// doesn't have, so a model that another version of the module saved is
	// an error and not a part with holes.
	DecodePart(data []byte) (any, error)
}

// Checker is a module that has checks, which judge a model.
//
// Assert in your package that your type is a Checker:
//
//	var _ module.Checker = Module{}
//
// Without that line, a method with a wrong signature still compiles, and Virga
// takes the module for one that isn't a Checker.
type Checker interface {
	// Checks returns the checks of the module, or nil when it has none.
	// virga status runs every check, and each check is also a command of
	// its own, such as virga cluster healthy for the check cluster.healthy.
	Checks() []model.NamedCheck
}

// Keeper stores the documents that modules keep about a cluster. A document is
// JSON that a module saves in a step of an operation and gets back in each
// later [Observer.Observe]. An example is the list of the instances that a
// power-off stopped, which the power-on starts again.
//
// Virga implements Keeper, and a module doesn't call it. A step keeps a
// document with Keep of [hosaka.cc/virga/plan.Action].
type Keeper interface {
	// Load returns every document that the modules keep about cluster, by
	// the name of the module. cluster is the identity that Target.Identity
	// returns.
	Load(ctx context.Context, cluster string) (map[string]json.RawMessage, error)

	// Save replaces the document that module keeps about cluster with doc.
	// An empty doc removes the document.
	Save(ctx context.Context, cluster, module string, doc json.RawMessage) error
}

// Diagnoser is a module that can say why a node fails. When a wait of an
// operation runs out of time, Virga asks every Diagnoser about every node and
// prints the answers under the name of the node.
//
// Assert in your package that your type is a Diagnoser:
//
//	var _ module.Diagnoser = Module{}
//
// Without that line, a method with a wrong signature still compiles, and Virga
// takes the module for one that isn't a Diagnoser.
type Diagnoser interface {
	// Diagnose asks node at its own address and returns what the module
	// found. Virga calls it for all nodes at the same time. The modules
	// together have one minute for a node, and then ctx ends.
	//
	// c is the last model that Virga has, and node is a name in its Nodes.
	// The model can be older than the failure. It can also have no part of
	// any module, so make sure with HasPart of model.Cluster that a part is
	// there before you read it.
	Diagnose(ctx context.Context, t *Target, c *model.Cluster, node string) Diagnosis
}

// Diagnosis is what one module found about one node.
type Diagnosis struct {
	// Lines are the findings, one on each line. Virga prints them indented
	// under the name of the node.
	Lines []string

	// Answered is true when the node answered a request of this module, on
	// any way to the node. If a virtual node answers no module, Virga adds
	// what the node's virtual machine says: its journals and the end of its
	// console log.
	Answered bool
}

// StatusColumns is a module that adds columns to the table that virga status
// prints. The table has a row for each node. The columns of a module come after
// Virga's own columns, in the order of the modules.
//
// Assert in your package that your type implements StatusColumns:
//
//	var _ module.StatusColumns = Module{}
//
// Without that line, a method with a wrong signature still compiles, and Virga
// takes the module for one without columns.
type StatusColumns interface {
	// StatusColumns returns the columns of the module, in the order that
	// the table shows them.
	StatusColumns() []Column
}

// Column is one column of a table with a row for each node. That is the table
// of virga status, for the columns of [StatusColumns], or the table of a
// module's status, for the columns of [Status].
type Column struct {
	// Header is the heading of the column. Virga's own headings are in
	// upper case, such as ANSWERS.
	Header string

	// Help is a phrase that says what the values of the column mean, such
	// as "whether anything answers at the node's address". The help of the
	// command that prints the table, virga status or virga <module> status,
	// prints it beside the heading. If Help is "", the help lists the
	// heading alone.
	Help string

	// Value returns the cell of one node. c is a model with the part of
	// every loaded [Observer], and node is a name in its Nodes. In the
	// table of a module's status, c also has what the Observe of the status
	// read.
	Value func(c *model.Cluster, node string) string
}

// ExecDescriber is a module whose Observe runs commands in instances of the
// cluster. Incus takes a POST request for that, so the help of the commands
// that read the cluster can't promise GET requests alone. The help names each
// such module and says what it runs, in the words that the module gives here.
//
// Assert in your package that your type is an ExecDescriber:
//
//	var _ module.ExecDescriber = Module{}
//
// Without that line, a method with a wrong signature still compiles, and Virga
// takes the module for one that isn't an ExecDescriber.
type ExecDescriber interface {
	// Executes returns which commands the module runs and where, as the end
	// of a sentence. The help prints "The <name> module also ", then this
	// text, then a period. An example is "runs ovn-sbctl in the instances
	// of OVN's centrals".
	Executes() string
}

// Seeds is what one module adds to the seeds of one node. The seeds are the
// files that IncusOS reads the configuration of a node from when it installs.
type Seeds struct {
	// Applications are the names of the IncusOS applications that the node
	// installs beside Incus, such as "incus-linstor".
	Applications []string

	// Interfaces are the names of the network devices that the module needs
	// on the node, such as the parent of a physical network. What a name
	// means depends on the kind of node.
	//
	// A virtual node has one interface, and that interface takes the name.
	// Without a name from any module, it is uplink. So the modules can't give
	// two different names for a virtual node, and Virga refuses to build such
	// an environment. A virtual environment also needs one name for all of its
	// nodes, so Virga refuses to build one where the name differs by node.
	//
	// A real node can have several. Each name must be an interface, a bond or
	// a VLAN in the hardware.network of the node in the topology.
	Interfaces []string
}

// Seeder is a module that adds to the seeds of a node, for example an IncusOS
// application that the module needs there.
//
// Assert in your package that your type is a Seeder:
//
//	var _ module.Seeder = Module{}
//
// Without that line, a method with a wrong signature still compiles, and Virga
// takes the module for one that isn't a Seeder.
type Seeder interface {
	// Seeds returns what the module adds for node in the topology t. Return
	// the zero Seeds to add nothing. Virga can ask about a node that t
	// doesn't have, so don't expect node among the nodes of t.
	Seeds(t *topology.Topology, node string) Seeds
}

// SeedsOf returns what all of modules add to the seeds of node in the topology
// t. It has the applications and the interfaces of every [Seeder] among
// modules, in the order of modules and each name once.
func SeedsOf(modules []Module, t *topology.Topology, node string) Seeds {
	var all Seeds

	for _, m := range modules {
		s, ok := m.(Seeder)
		if !ok {
			continue
		}

		seeds := s.Seeds(t, node)
		all.Applications = appendNew(all.Applications, seeds.Applications)
		all.Interfaces = appendNew(all.Interfaces, seeds.Interfaces)
	}

	return all
}

// appendNew appends to all each of names that all doesn't have.
func appendNew(all, names []string) []string {
	for _, name := range names {
		if !slices.Contains(all, name) {
			all = append(all, name)
		}
	}

	return all
}

// ChecksOf returns the checks of m, and nil when m isn't a [Checker].
func ChecksOf(m Module) []model.NamedCheck {
	c, ok := m.(Checker)
	if !ok {
		return nil
	}

	return c.Checks()
}

// Order returns modules in the order that Virga observes them: each module
// after the modules that its Reads names. Where the reads leave a choice, the
// module that is earlier in modules comes first.
//
// It returns an error when a name is empty or "core", when two modules have the
// same name, when a module reads one that modules doesn't have, and when the
// reads form a cycle.
func Order(modules []Module) ([]Module, error) {
	listed := map[string]bool{}

	for _, m := range modules {
		name := m.Name()
		if name == "" || name == model.CoreName {
			return nil, fmt.Errorf("a module can't be named %q", name)
		}

		if listed[name] {
			return nil, fmt.Errorf("module %s is listed twice", name)
		}

		listed[name] = true
	}

	for _, m := range modules {
		for _, read := range m.Reads() {
			if !listed[read] {
				return nil, fmt.Errorf("module %s reads %s, which the module list lacks", m.Name(), read)
			}
		}
	}

	placed := map[string]bool{}
	ready := func(m Module) bool {
		return !placed[m.Name()] && !slices.ContainsFunc(m.Reads(), func(read string) bool { return !placed[read] })
	}

	ordered := make([]Module, 0, len(modules))

	for len(ordered) < len(modules) {
		i := slices.IndexFunc(modules, ready)
		if i < 0 {
			return nil, fmt.Errorf("modules %s can't be ordered, their reads form a cycle", strings.Join(unplaced(modules, placed), ", "))
		}

		placed[modules[i].Name()] = true
		ordered = append(ordered, modules[i])
	}

	return ordered, nil
}

func unplaced(modules []Module, placed map[string]bool) []string {
	var names []string

	for _, m := range modules {
		if !placed[m.Name()] {
			names = append(names, m.Name())
		}
	}

	return names
}

// Codec returns the decoder of each module's part, which is the module's
// DecodePart under the module's name. The decoder is nil for a module that
// isn't an [Observer]. Give the codec to [model.Decode] or [model.Load] to read
// a saved model that has the parts of these modules.
func Codec(modules []Module) model.Codec {
	codec := model.Codec{}

	for _, m := range modules {
		codec[m.Name()] = nil

		o, ok := m.(Observer)
		if ok {
			codec[m.Name()] = o.DecodePart
		}
	}

	return codec
}
