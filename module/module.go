// Package module is what a module implements, the order modules observe in, and the target they reach a cluster through.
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

// Module owns one part of the model: it observes it, decodes it from a recorded model and checks it.
type Module interface {
	// Name is the key of its part in the model.
	Name() string

	// Reads names the modules whose parts it reads.
	Reads() []string

	// Observe returns the module's part, given the model built so far and what the module kept, nil when nothing. t is this observation's copy of the target.
	Observe(ctx context.Context, t *Target, c *model.Cluster, kept json.RawMessage) (part any, err error)

	// DecodePart reads its part from a recorded model.
	DecodePart(data []byte) (any, error)

	// Checks are what virga status evaluates.
	Checks() []model.NamedCheck
}

// Keeper stores what modules keep about one cluster, SPEC 5.5.
type Keeper interface {
	// Load is every module's document, by module name.
	Load(ctx context.Context, cluster string) (map[string]json.RawMessage, error)

	// Save replaces a module's document.
	Save(ctx context.Context, cluster, module string, doc json.RawMessage) error
}

// Diagnoser is a module that explains a node's failure.
type Diagnoser interface {
	Diagnose(ctx context.Context, t *Target, c *model.Cluster, node string) Diagnosis
}

// Diagnosis is what a module could tell about one node.
type Diagnosis struct {
	Lines    []string
	Answered bool // the node answered this module on some route
}

// StatusColumns is a module that adds columns to virga status.
type StatusColumns interface {
	StatusColumns() []Column
}

// Column is one column of virga status, with a value per node.
type Column struct {
	Header string
	Help   string // what its values say, for virga status --help, "" for nothing
	Value  func(c *model.Cluster, node string) string
}

// Executor is a module whose Observe runs commands in instances of the cluster, which takes more than GET requests.
type Executor interface {
	// Executes is which commands it runs and where, as the help says it after "The <name> module also".
	Executes() string
}

// Seeds is a module's part in one node's seeds.
type Seeds struct {
	Applications []string // the IncusOS applications it adds
}

// Seeder is a module with a part in a node's seeds. It can be asked for a node t lacks.
type Seeder interface {
	Seeds(t *topology.Topology, node string) Seeds
}

// SeedsOf is every module's part for node, each application once, in module order.
func SeedsOf(modules []Module, t *topology.Topology, node string) Seeds {
	var all Seeds

	for _, m := range modules {
		s, ok := m.(Seeder)
		if !ok {
			continue
		}

		for _, application := range s.Seeds(t, node).Applications {
			if !slices.Contains(all.Applications, application) {
				all.Applications = append(all.Applications, application)
			}
		}
	}

	return all
}

// Order sorts modules so each comes after the modules it reads, taking the first in list order whose reads are placed.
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

// Codec is the decoder of each module's part, for model.Decode.
func Codec(modules []Module) model.Codec {
	codec := model.Codec{}

	for _, m := range modules {
		codec[m.Name()] = m.DecodePart
	}

	return codec
}
