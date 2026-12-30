// Package op declares operations. An operation is a command of a module that
// changes a cluster, such as virga cluster join. It observes the cluster,
// decides a plan, and only then acts.
//
// A module declares an operation in three parts:
//
//   - An arguments struct, whose fields are the positional arguments and the
//     flags of the command.
//   - A [Spec], which has the name of the operation, its help, and the plan
//     function that decides what the operation does.
//   - A call of [New] with the spec, usually in a package variable. The module
//     returns the result from the Operations method of [Owner].
//
// This declares the command virga backup run <volume>:
//
//	type RunArgs struct {
//		Volume string `arg:"volume" help:"The volume to back up"`
//		Verify bool   `flag:"verify" help:"Read the backup again"`
//	}
//
//	var Run = op.New(op.Spec[RunArgs]{
//		Name:    "run",
//		Summary: "Back up a volume",
//		Plan:    planRun,
//	})
//
//	func planRun(p *plan.Plan, c *model.Cluster, a RunArgs) { ... }
//
// # The arguments struct
//
// Each exported field of the struct is one argument, and it has exactly one of
// two tags. The tag arg:"name" makes a positional argument, and the tag
// flag:"name" makes the flag --name. The tag help:"..." is the text that the
// help prints for the argument.
//
// A field is a string, a bool, an int, a []string, or a type that implements
// both [encoding.TextMarshaler] and [encoding.TextUnmarshaler]. A []string
// takes more than one value. These rules hold too:
//
//   - A positional argument is required, so its zero value means that it is
//     missing. A flag is optional.
//   - A positional argument can't be a bool, and a positional []string must be
//     the last positional.
//   - A flag can't have a name that every operation has already: dry-run, yes,
//     detach, cluster, env, format and help.
//
// # Running an operation
//
// [Operation.With] makes an [Intent] from the operation and its arguments. A
// test gives the intent to the test harness, which runs the operation on an
// environment.
//
// # What else a module can declare
//
// [LocalOwner] gives a module commands that reach no cluster. [Power] marks the
// module that powers a whole cluster off and on. [Through] is for a module
// whose part in another module's operation has hooks of its own.
//
// Start with [Spec] and [New].
package op

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/release"
	"hosaka.cc/virga/topology"
)

// Spec declares one operation: its name, its help, and what carries it out. A
// is the arguments struct of the operation, which the package comment
// describes.
//
// A spec has either a Plan or a Command. Give it to [New].
type Spec[A any] struct {
	// Name is the name of the operation within its module, such as
	// "bootstrap". The command is then virga <module> bootstrap.
	Name string

	// Summary says what the operation does, in one line without a period at
	// the end. The help lists the command with it.
	Summary string

	// Description is the text that the help of the command starts with. It
	// is plain text with its own line breaks, because the help prints it as
	// it is. Virga's own texts keep to 88 columns. Virga adds the
	// arguments, what the plan does first, and the exit codes after it.
	Description string

	// Examples are command lines that run the operation, such as "virga
	// cluster join node-3". Write them without indentation.
	Examples []string

	// Plan is the plan function. It adds the gates, the steps, the waits
	// and the postconditions of the operation to p, for the model c and the
	// arguments a. It only decides: it reads c and doesn't reach the
	// cluster. When the operation is resumed, Virga calls it again with the
	// model that the first run planned from.
	Plan func(p *plan.Plan, c *model.Cluster, a A)

	// Command is the path of an external command that carries the operation
	// out, in place of a Plan. A relative path is from the virga/
	// directory. Virga gives the command the arguments as JSON on its
	// stdin, and a configuration of the Incus client whose default remote
	// is the cluster. The exit code 2 means that the command refused and
	// changed nothing, and any other code but 0 means that it failed.
	Command string

	// Posts returns the postconditions of an operation that a Command
	// carries out. Virga waits for them when the command ended. Only a spec
	// with a Command can have it.
	Posts func(a A) []model.NamedCheck

	// TakesPart reports whether the module m implements one of the hook
	// interfaces of this operation, and so adds entries to its plan. The
	// help of the command names the modules that take part. If TakesPart is
	// nil, no module does.
	TakesPart func(m module.Module) bool

	// Forms marks an operation that forms its cluster. For such an
	// operation, --cluster can name a remote that the Incus client doesn't
	// have yet.
	Forms bool

	// Observe reads what the operation needs beyond the observation, and
	// puts it into its module's part of c. It changes nothing on the
	// cluster. Virga calls it once for each run, on the model that the run
	// starts with, before Plan or Command. It calls it again on each model
	// that it observes while a gate waits to hold. If Observe is nil, the
	// operation reads nothing more.
	Observe func(ctx context.Context, t *module.Target, c *model.Cluster) error
}

// New returns the operation that the spec s declares. Call it once for each
// operation, usually to set a package variable, and return that variable from
// the Operations method of the module.
//
// New panics when the spec has no Name, when it has neither a Plan nor a
// Command or has both, when it has Posts without a Command, and when the
// arguments struct A breaks one of the rules for its fields and tags.
func New[A any](s Spec[A]) *Operation[A] {
	t := reflect.TypeFor[A]()

	switch {
	case s.Name == "":
		panic(fmt.Sprintf("op.New: a spec with arguments %s has no Name", t))
	case s.Plan == nil && s.Command == "":
		panic(fmt.Sprintf("op.New: operation %s has no Plan or Command", s.Name))
	case s.Plan != nil && s.Command != "":
		panic(fmt.Sprintf("op.New: operation %s has both a Plan and a Command", s.Name))
	case s.Posts != nil && s.Command == "":
		panic(fmt.Sprintf("op.New: operation %s has Posts and no Command", s.Name))
	}

	fs, err := fieldsOf(t)
	if err != nil {
		panic(fmt.Sprintf("op.New: operation %s: %v", s.Name, err))
	}

	return &Operation[A]{spec: s, fields: fs}
}

// Operation is one declared operation: a [Spec] and the arguments that [New]
// read from its arguments struct A. It implements [Definition], which is how
// Virga handles operations of every arguments type.
type Operation[A any] struct {
	spec   Spec[A]
	fields fields
}

// With returns the intent to run the operation with the arguments a. A test
// gives the intent to the test harness, and a module returns one from the
// methods of [Power].
func (o *Operation[A]) With(a A) Intent {
	return intent[A]{op: o, args: a}
}

// Name returns the name of the operation within its module, such as "join".
func (o *Operation[A]) Name() string {
	return o.spec.Name
}

// Summary returns the one line that says what the operation does.
func (o *Operation[A]) Summary() string {
	return o.spec.Summary
}

// Description returns the text that the help of the operation's command starts
// with.
func (o *Operation[A]) Description() string {
	return o.spec.Description
}

// Examples returns command lines that run the operation.
func (o *Operation[A]) Examples() []string {
	return o.spec.Examples
}

// Command returns the path of the external command that carries the operation
// out. It returns "" when the operation has a plan function.
func (o *Operation[A]) Command() string {
	return o.spec.Command
}

// Args returns the arguments of the operation, in the order of the fields of
// its arguments struct.
func (o *Operation[A]) Args() []Arg {
	args := make([]Arg, 0, len(o.fields))
	for _, f := range o.fields {
		args = append(args, f.Arg)
	}

	return args
}

// TakesPart reports whether the module m implements one of the hook interfaces
// of the operation. It is false for every module when the spec has no
// TakesPart.
func (o *Operation[A]) TakesPart(m module.Module) bool {
	return o.spec.TakesPart != nil && o.spec.TakesPart(m)
}

// Forms reports whether the operation forms its cluster, so that the cluster
// can have no remote yet.
func (o *Operation[A]) Forms() bool {
	return o.spec.Forms
}

// Parse returns the intent to run the operation with arguments from two
// sources. base is the JSON of an earlier intent, as [Intent.JSON] returns it,
// or nil. values has the values that a command line gave, by the name of the
// argument, and each one replaces the value in base.
//
// Parse returns an error for a name that is no argument of the operation, for a
// value that doesn't fit the type of its field, and for a positional argument
// that is missing.
func (o *Operation[A]) Parse(base json.RawMessage, values map[string][]string) (Intent, error) {
	var a A

	err := o.fields.parse(reflect.ValueOf(&a).Elem(), base, values)
	if err != nil {
		return nil, err
	}

	return o.With(a), nil
}

// Definition is an operation without the type of its arguments. Virga handles
// every operation through it, and a module returns its operations as
// Definitions. The only implementation is [Operation], which [New] returns.
type Definition interface {
	// Name returns the name of the operation within its module.
	Name() string

	// Summary returns the one line that says what the operation does.
	Summary() string

	// Description returns the text that the help of the command starts
	// with.
	Description() string

	// Examples returns command lines that run the operation.
	Examples() []string

	// Command returns the path of the external command that carries the
	// operation out, or "" when the operation has a plan function.
	Command() string

	// Args returns the arguments of the operation, in the order of the
	// fields of its arguments struct.
	Args() []Arg

	// TakesPart reports whether the module m implements one of the hook
	// interfaces of the operation.
	TakesPart(m module.Module) bool

	// Forms reports whether the operation forms its cluster, so that the
	// cluster can have no remote yet.
	Forms() bool

	// Parse returns the intent to run the operation. base is the JSON of an
	// earlier intent, or nil. values has the values of a command line, by
	// the name of the argument, and each one replaces the value in base.
	Parse(base json.RawMessage, values map[string][]string) (Intent, error)
}

// Intent is one operation together with its arguments: the wish to run it.
// [Operation.With] makes one. A test gives it to the test harness, and Virga
// saves its JSON in the record of the operation.
type Intent interface {
	// Definition returns the operation that the intent runs.
	Definition() Definition

	// JSON returns the arguments as a JSON object, with the name of each
	// argument as its key. Every argument is in it, also one that has its
	// zero value.
	JSON() json.RawMessage

	// Observe calls the Observe of the operation's spec, which reads what
	// the operation needs beyond the observation into c. It does nothing
	// when the spec has none.
	Observe(ctx context.Context, t *module.Target, c *model.Cluster) error

	// Plan adds the entries of the operation to p, for the model c and the
	// arguments of the intent. For an operation that a command carries out,
	// it adds only the postconditions.
	Plan(p *plan.Plan, c *model.Cluster)
}

// intent is an Operation[A] with its arguments.
type intent[A any] struct {
	op   *Operation[A]
	args A
}

// Definition is the operation the intent runs.
func (i intent[A]) Definition() Definition {
	return i.op
}

// JSON is the intent's arguments as an object keyed by their names.
func (i intent[A]) JSON() json.RawMessage {
	return i.op.fields.json(reflect.ValueOf(&i.args).Elem())
}

// Observe reads what the operation needs beyond the observation into c, nothing when its spec has no Observe.
func (i intent[A]) Observe(ctx context.Context, t *module.Target, c *model.Cluster) error {
	if i.op.spec.Observe == nil {
		return nil
	}

	return i.op.spec.Observe(ctx, t, c)
}

// Plan adds the operation's entries for the intent's arguments to p, only its postconditions when a command carries it out.
func (i intent[A]) Plan(p *plan.Plan, c *model.Cluster) {
	s := i.op.spec

	switch {
	case s.Command == "":
		s.Plan(p, c, i.args)
	case s.Posts != nil:
		for _, post := range s.Posts(i.args) {
			p.Post(post.Name, post.Check)
		}
	}
}

// Owner is a module that owns operations. Each operation becomes the command
// virga <module> <operation>.
type Owner interface {
	// Operations returns the operations of the module, in the order in
	// which the help lists them. Return the same values each time, which
	// are the results of New, because Virga compares them to find the owner
	// of an operation.
	Operations() []Definition
}

// Find returns the operation with the name "<module>.<operation>", such as
// "cluster.join", among the operations of modules. It reports false when no
// module has it.
func Find(modules []module.Module, name string) (Definition, bool) {
	moduleName, opName, ok := strings.Cut(name, ".")
	if !ok {
		return nil, false
	}

	for _, m := range modules {
		owner, ok := m.(Owner)
		if !ok || m.Name() != moduleName {
			continue
		}

		for _, d := range owner.Operations() {
			if d.Name() == opName {
				return d, true
			}
		}
	}

	return nil, false
}

// OwnerOf returns the module among modules that owns the operation d, and the
// full name of d, which is "<module>.<operation>". The record of an operation
// has that name. It reports false when no module returns d from its Operations.
func OwnerOf(modules []module.Module, d Definition) (owner module.Module, name string, ok bool) {
	for _, m := range modules {
		o, isOwner := m.(Owner)
		if isOwner && slices.Contains(o.Operations(), d) {
			return m, m.Name() + "." + d.Name(), true
		}
	}

	return nil, "", false
}

// Through is a module whose part in another module's operation has hook
// interfaces of its own. A third module then takes part in the operation
// through this one. An example is the linstor module in virga incusos update,
// where it asks the module that upgrades the LINSTOR controller.
type Through interface {
	// TakesPartThrough reports whether the module m implements a hook
	// interface that this module's part in the operation d has.
	TakesPartThrough(d Definition, m module.Module) bool
}

// TakingPart returns the modules that take part in the operation d, in the
// order of modules. A module takes part when the TakesPart of d says so, and
// when a module that takes part names it through [Through].
func TakingPart(modules []module.Module, d Definition) []module.Module {
	taking := map[string]bool{}

	var take func(m module.Module)

	take = func(m module.Module) {
		taking[m.Name()] = true

		through, ok := m.(Through)
		if !ok {
			return
		}

		for _, each := range modules {
			if !taking[each.Name()] && through.TakesPartThrough(d, each) {
				take(each)
			}
		}
	}

	for _, m := range modules {
		if !taking[m.Name()] && d.TakesPart(m) {
			take(m)
		}
	}

	return slices.DeleteFunc(slices.Clone(modules), func(m module.Module) bool { return !taking[m.Name()] })
}

// Working returns the modules that a run of the operation d is made of: the
// owner of d and the modules that take part in it, in the order of modules.
func Working(modules []module.Module, d Definition) []module.Module {
	working := map[string]bool{}
	for _, m := range TakingPart(modules, d) {
		working[m.Name()] = true
	}

	owner, _, ok := OwnerOf(modules, d)
	if ok {
		working[owner.Name()] = true
	}

	return slices.DeleteFunc(slices.Clone(modules), func(m module.Module) bool { return !working[m.Name()] })
}

// ErrRefused is the mark of a local command that refused to run and changed
// nothing. When the Run of a [Local] returns an error that wraps it, the
// command exits with code 2.
var ErrRefused = errors.New("refused")

// Local is a local command of a module: a command that reaches no cluster and
// has no plan, such as virga incusos media, which writes an install image. A
// module returns its local commands from the Locals method of [LocalOwner].
type Local struct {
	// Name is the name of the command within its module, Summary is the one
	// line that the help lists it with, and Description is the text that
	// its help starts with.
	Name, Summary, Description string

	// Examples are command lines that run the command, without indentation.
	Examples []string

	// Args are the positional arguments and the flags of the command.
	Args []Arg

	// Run carries the command out. values has the values that the command
	// line gave, by the name of the argument. A positional argument always
	// has a value, and a flag has one only when the command line set it.
	// Wrap ErrRefused in the error when the command refuses to run.
	Run func(ctx context.Context, in LocalInput, values map[string][]string) error
}

// LocalInput is what the Run of a [Local] works with.
type LocalInput struct {
	// Topology is the topology as the setup gave it, with the hardware
	// section of each node.
	Topology *topology.Topology

	// Store is the release store, which keeps the IncusOS releases that
	// Virga downloaded.
	Store *release.Store

	// Seeds returns what the loaded modules add to the seeds of node. The
	// seeds are the files from which IncusOS reads the configuration of a
	// node during the install.
	Seeds func(node string) module.Seeds

	// ClientCertificate returns the certificate, as PEM, that the Incus
	// client presents to remote. For "" it returns the client's own
	// certificate. It returns "" when the client has no such certificate or
	// lacks its key.
	ClientCertificate func(remote string) (string, error)

	// Out is where the command prints, which is the stdout of virga.
	Out io.Writer
}

// LocalOwner is a module that has local commands. Each one becomes the command
// virga <module> <name>.
type LocalOwner interface {
	// Locals returns the local commands of the module.
	Locals() []Local
}

// Power is a module that powers a whole cluster off and on. The commands virga
// env stop and virga env start run its operations on the cluster of an
// environment. Of Virga's own modules, the cluster module implements it.
type Power interface {
	// PowerOff returns the intent that powers the cluster off.
	PowerOff() Intent

	// PowerOn returns the intent that powers the cluster on again.
	PowerOn() Intent
}

// PowerOf returns the first of modules that implements [Power], and reports
// false when none does.
func PowerOf(modules []module.Module) (Power, bool) {
	for _, m := range modules {
		p, ok := m.(Power)
		if ok {
			return p, true
		}
	}

	return nil, false
}
