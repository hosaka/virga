package env

import (
	"context"
	"encoding/json"
	"strings"

	"hosaka.cc/virga/internal/substrate"
	"hosaka.cc/virga/module"
)

// keyKept is the prefix of what a module keeps, user.virga.kept.<module>.
const keyKept = "user.virga.kept."

// Keeper returns the store of the documents that the modules keep about the
// cluster of the environment. A kept document is JSON that a module saves in a
// step of an operation and gets back in each later observation.
// [hosaka.cc/virga/internal/engine.ForEnv] puts this store into the target of the
// environment.
//
// The store holds the document of a module on the project, under the key
// user.virga.kept.<module>. The project is for one cluster, so Load and Save of
// the store ignore the cluster that they are given.
func (e *Env) Keeper() module.Keeper {
	return keeper{project: e.Project}
}

// keeper keeps on a project, which is the cluster, so it ignores the cluster's name.
type keeper struct {
	project *substrate.Project
}

// Load is every module's document, by module name.
func (k keeper) Load(context.Context, string) (map[string]json.RawMessage, error) {
	keys, err := k.project.Keys()
	if err != nil {
		return nil, err
	}

	docs := map[string]json.RawMessage{}

	for key, value := range keys {
		name, ok := strings.CutPrefix(key, keyKept)
		if ok {
			docs[name] = json.RawMessage(value)
		}
	}

	return docs, nil
}

// Save replaces a module's document. A nil or empty one sets the key to "", which Incus removes.
func (k keeper) Save(_ context.Context, _, name string, doc json.RawMessage) error {
	return k.project.SetKeys(map[string]string{keyKept + name: string(doc)})
}
