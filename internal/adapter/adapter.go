// Package adapter creates, finds and builds a repository's virga directory, the Go module that builds Virga with the repository's own topology and modules.
package adapter

import (
	"os"
	"path/filepath"
	"strings"
)

// DirEnv is set by the launcher for the binary it runs, to the absolute path of the virga directory the binary was built from.
const DirEnv = "VIRGA_DIR"

// Own is the path of Virga's own module.
const Own = "hosaka.cc/virga"

// Find is the nearest virga directory with a go.mod that isn't Virga's own, in the absolute path from or in a directory above it. It resolves the symlinks of from first, as git does.
func Find(from string) (dir string, found bool) {
	resolved, err := filepath.EvalSymlinks(from)
	if err == nil {
		from = resolved
	}

	for {
		dir = filepath.Join(from, "virga")
		if isAdapter(dir) {
			return dir, true
		}

		parent := filepath.Dir(from)
		if parent == from {
			return "", false
		}

		from = parent
	}
}

// isAdapter reports whether dir has a go.mod that isn't Virga's own. One it can't read counts, since the build then says what is wrong with it.
func isAdapter(dir string) bool {
	path := filepath.Join(dir, "go.mod")

	_, err := os.Stat(path)
	if err != nil {
		return false
	}

	goMod, err := os.ReadFile(path)

	return err != nil || modulePath(goMod) != Own
}

// modulePath is the path the module directive of a go.mod declares.
func modulePath(gomod []byte) string {
	for line := range strings.Lines(string(gomod)) {
		f := strings.Fields(line)
		if len(f) > 1 && f[0] == "module" {
			return strings.Trim(f[1], "\"`")
		}
	}

	return ""
}
