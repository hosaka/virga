package runtime

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"hosaka.cc/virga/module"
)

// keptSuffix ends the name of a module's kept document, <module>.json.
const keptSuffix = ".json"

// FileKeeper stores what modules keep about real clusters, <state>/virga/clusters/<cluster>/<module>.json.
func FileKeeper(stateDir string) module.Keeper { // "" is StateDir()
	return fileKeeper{dir: filepath.Join(cmp.Or(stateDir, StateDir()), "clusters")}
}

// fileKeeper keeps a file per module in a directory per cluster.
type fileKeeper struct {
	dir string
}

// Load is every module's document, by module name. A cluster never saved has none.
func (k fileKeeper) Load(_ context.Context, cluster string) (map[string]json.RawMessage, error) {
	if cluster == "" {
		return nil, errNoName
	}

	entries, err := os.ReadDir(filepath.Join(k.dir, cluster))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}

	docs := map[string]json.RawMessage{}

	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), keptSuffix)
		if !ok || !entry.Type().IsRegular() {
			continue
		}

		data, err := os.ReadFile(filepath.Join(k.dir, cluster, entry.Name()))
		if err != nil {
			return nil, err
		}

		docs[name] = data
	}

	return docs, nil
}

// Save replaces a module's document through a temporary file. A nil or empty one removes it.
func (k fileKeeper) Save(_ context.Context, cluster, name string, doc json.RawMessage) error {
	if cluster == "" {
		return errNoName
	}

	dir := filepath.Join(k.dir, cluster)
	path := filepath.Join(dir, name+keptSuffix)

	if len(doc) == 0 {
		err := os.Remove(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}

		return err
	}

	err := os.MkdirAll(dir, 0o700)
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
