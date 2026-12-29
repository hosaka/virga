package runtime

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"hosaka.cc/virga/module"
)

// keptSuffix ends the name of a module's kept document, <module>.json.
const keptSuffix = ".json"

// FileKeeper returns the keeper that stores the kept documents of real clusters
// in files. A kept document is JSON that a module saves about a cluster in a
// step of an operation and gets back in each later observation.
//
// The file of a document is clusters/<cluster>/<module>.json under stateDir,
// where <cluster> is the identity of the cluster. If stateDir is "", FileKeeper
// uses [StateDir]. FileKeeper itself reads and writes nothing.
//
// Save writes a document through a temporary file, so the file always has a
// whole document. An empty document removes the file. Load returns an empty map
// for a cluster without documents. Both return an error for an identity that is
// "" or that can't be the name of a directory.
func FileKeeper(stateDir string) module.Keeper { // "" is StateDir()
	return fileKeeper{dir: filepath.Join(cmp.Or(stateDir, StateDir()), "clusters")}
}

// fileKeeper keeps a file per module in a directory per cluster.
type fileKeeper struct {
	dir string
}

// clusterDir is the directory of cluster's documents. It refuses a cluster without a name and one whose name isn't a directory's.
func (k fileKeeper) clusterDir(cluster string) (string, error) {
	switch {
	case cluster == "":
		return "", errNoName
	case cluster == "." || cluster == ".." || filepath.Base(cluster) != cluster:
		return "", fmt.Errorf("the cluster's name %q isn't one a directory can have", cluster)
	}

	return filepath.Join(k.dir, cluster), nil
}

// Load is every module's document, by module name. A cluster never saved has none.
func (k fileKeeper) Load(_ context.Context, cluster string) (map[string]json.RawMessage, error) {
	dir, err := k.clusterDir(cluster)
	if err != nil {
		return nil, err
	}

	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}

	docs := map[string]json.RawMessage{}

	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), keptSuffix)
		if !ok || !entry.Type().IsRegular() {
			continue
		}

		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, err
		}

		docs[name] = data
	}

	return docs, nil
}

// Save replaces a module's document through a temporary file. A nil or empty one removes it.
func (k fileKeeper) Save(_ context.Context, cluster, name string, doc json.RawMessage) error {
	dir, err := k.clusterDir(cluster)
	if err != nil {
		return err
	}

	path := filepath.Join(dir, name+keptSuffix)

	if len(doc) == 0 {
		err = os.Remove(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}

		return err
	}

	err = os.MkdirAll(dir, 0o700)
	if err != nil {
		return err
	}

	return replaceFile(path, doc)
}

// replaceFile writes data to path whole or not at all, through a temporary file of mode 0600 renamed over it.
func replaceFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}

	defer os.Remove(tmp.Name())

	_, err = tmp.Write(data)
	if err != nil {
		tmp.Close()

		return err
	}

	err = tmp.Close()
	if err != nil {
		return err
	}

	return os.Rename(tmp.Name(), path)
}
