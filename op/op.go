// Package op declares operations: a spec, the arguments struct that types it, and the intent to run it.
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

// Spec is an operation's name, its help and the plan or external command that carries it out, typed by its arguments struct A.
type Spec[A any] struct {
	Name        string // "bootstrap", as in virga <module> bootstrap
	Summary     string
	Description string
	Examples    []string // command lines, without indent
	Plan        func(p *plan.Plan, c *model.Cluster, a A)
	Command     string                       // the path of the external command that carries it out, in place of Plan, SPEC 7.1
	Posts       func(a A) []model.NamedCheck // a command's postconditions, with Command only
	TakesPart   func(m module.Module) bool   // whether m implements one of the operation's hooks. nil: none does.
	Forms       bool                         // it forms its cluster, so --cluster may name a remote the Incus client doesn't have yet

	// Observe reads what the operation needs beyond the observation into its module's part of c, and changes nothing. It runs once per run, on the live model the run starts with, before Plan or Command, and again on each model that is observed while a gate waits to hold. nil reads nothing.
	Observe func(ctx context.Context, t *module.Target, c *model.Cluster) error
}

// New makes the operation of a spec. It panics on a spec or an arguments struct it can't use.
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

// Operation is a spec with the arguments New read from its struct.
type Operation[A any] struct {
	spec   Spec[A]
	fields fields
}

// With is the intent to run the operation with a.
func (o *Operation[A]) With(a A) Intent {
	return intent[A]{op: o, args: a}
}

// Name is the operation's name within its module.
func (o *Operation[A]) Name() string {
	return o.spec.Name
}

// Summary is the operation's one-line summary.
func (o *Operation[A]) Summary() string {
	return o.spec.Summary
}

// Description is what the operation's help says of it.
func (o *Operation[A]) Description() string {
	return o.spec.Description
}

// Examples are command lines that run the operation.
func (o *Operation[A]) Examples() []string {
	return o.spec.Examples
}

// Command is the external command that carries the operation out, "" when its plan does.
func (o *Operation[A]) Command() string {
	return o.spec.Command
}

// Args are the operation's arguments, in field order.
func (o *Operation[A]) Args() []Arg {
	args := make([]Arg, 0, len(o.fields))
	for _, f := range o.fields {
		args = append(args, f.Arg)
	}

	return args
}

// TakesPart reports whether m implements one of the operation's hooks.
func (o *Operation[A]) TakesPart(m module.Module) bool {
	return o.spec.TakesPart != nil && o.spec.TakesPart(m)
}

// Forms reports whether the operation forms its cluster, which may have no remote yet.
func (o *Operation[A]) Forms() bool {
	return o.spec.Forms
}

// Parse is the intent of base, the JSON of an earlier intent or nil, with each of values set over it.
func (o *Operation[A]) Parse(base json.RawMessage, values map[string][]string) (Intent, error) {
	var a A

	err := o.fields.parse(reflect.ValueOf(&a).Elem(), base, values)
	if err != nil {
		return nil, err
	}

	return o.With(a), nil
}

// Definition is an operation as the engine sees it, whatever its arguments.
type Definition interface {
	Name() string
	Summary() string
	Description() string
	Examples() []string
	Command() string // the external command that carries it out, "" when its plan does
	Args() []Arg     // in field order
	TakesPart(m module.Module) bool
	Forms() bool // it forms its cluster, which may have no remote yet
	// Parse is the intent of base, the JSON of an earlier intent or nil, with each of values set over it.
	Parse(base json.RawMessage, values map[string][]string) (Intent, error)
}

// Intent is an operation with its arguments.
type Intent interface {
	Definition() Definition
	JSON() json.RawMessage // an object keyed by the arguments' names, every argument in it
	// Observe reads what the operation needs beyond the observation into c, nothing when its spec has no Observe.
	Observe(ctx context.Context, t *module.Target, c *model.Cluster) error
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

// Owner is a module that owns operations.
type Owner interface {
	Operations() []Definition
}

// Find is the operation named "<module>.<operation>" among the modules.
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

// OwnerOf is the module among modules that owns d, and d's name as a record has it, "<module>.<operation>".
func OwnerOf(modules []module.Module, d Definition) (owner module.Module, name string, ok bool) {
	for _, m := range modules {
		o, isOwner := m.(Owner)
		if isOwner && slices.Contains(o.Operations(), d) {
			return m, m.Name() + "." + d.Name(), true
		}
	}

	return nil, "", false
}

// Through is a module whose part in an operation has hooks of its own.
type Through interface {
	// TakesPartThrough reports whether m answers a hook this module's part in d has.
	TakesPartThrough(d Definition, m module.Module) bool
}

// TakingPart are the modules that take part in d, directly or through one that does, in module order.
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

// Working are the modules d's run is made of, its owner and those that take part, in module order.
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

// ErrRefused marks a local command's refusal, exit code 2.
var ErrRefused = errors.New("refused")

// Local is a command of a module that reaches no cluster and has no plan.
type Local struct {
	Name, Summary, Description string
	Examples                   []string // command lines, without indent
	Args                       []Arg

	// Run carries the command out with the values given, by argument name. A positional always has one, a flag only when it was set.
	Run func(ctx context.Context, in LocalInput, values map[string][]string) error
}

// LocalInput is what a local command works with.
type LocalInput struct {
	Topology *topology.Topology // as the setup gave it, with its hardware
	Store    *release.Store
	Seeds    func(node string) module.Seeds // the loaded modules' part in a node's seeds
	// ClientCertificate is the PEM certificate the remote is reached with, the client's own for "", and "" when the client lacks it or its key.
	ClientCertificate func(remote string) (string, error)
	Out               io.Writer
}

// LocalOwner is a module with local commands.
type LocalOwner interface {
	Locals() []Local
}

// Power is a module that powers a whole cluster off and on, which virga env stop and start run.
type Power interface {
	PowerOff() Intent
	PowerOn() Intent
}

// PowerOf is the first of modules that implements Power.
func PowerOf(modules []module.Module) (Power, bool) {
	for _, m := range modules {
		p, ok := m.(Power)
		if ok {
			return p, true
		}
	}

	return nil, false
}
