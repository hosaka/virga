package adapter_test

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga/adapter"
)

// TestExamplesKeepWhatInitWrites holds each example's virga directory to what init writes for the example's name.
func TestExamplesKeepWhatInitWrites(t *testing.T) {
	source := checkout(t, goTool(t))

	dirs, err := filepath.Glob(filepath.Join(source, "examples", "*", "virga"))
	if err != nil || len(dirs) == 0 {
		t.Fatalf("Glob() = %q, %v, want an example", dirs, err)
	}

	for _, dir := range dirs {
		name := filepath.Base(filepath.Dir(dir))

		t.Run(name, func(t *testing.T) { keepsWhatInitWrites(t, source, dir, name) })
	}
}

// keepsWhatInitWrites fails the test unless the example's directory dir has init's go.mod but for its replace line, the running toolchain's go line, requirements that Virga's own go.mod has at the same version, and which of them are direct, every line of init's main.go but those an example changes, cluster-basic's copy of the files all examples share, and for cluster-basic init's topology.yaml.
func keepsWhatInitWrites(t *testing.T, source, dir, name string) {
	t.Helper()

	in := t.TempDir()

	var stderr bytes.Buffer

	err := adapter.Init(t.Context(), adapter.InitOptions{In: in, Name: name, Replace: source, Stderr: &stderr})
	if err != nil {
		t.Fatalf("Init() = %v\n%s", err, &stderr)
	}

	written := filepath.Join(in, "virga")

	want, got := requirements(t, filepath.Join(written, "go.mod")), requirements(t, filepath.Join(dir, "go.mod"))
	virgas := requirements(t, filepath.Join(source, "go.mod"))

	got = slices.DeleteFunc(got, func(line string) bool { return !slices.Contains(want, line) && slices.Contains(virgas, line) })

	if !slices.Equal(got, want) {
		t.Errorf("go.mod has the lines\n%s\nwant init's\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	own := linesBut(t, filepath.Join(dir, "main.go"))
	for _, line := range linesBut(t, filepath.Join(written, "main.go"), "// ", "\tModules: ", "\tLayers: ") {
		if !slices.Contains(own, line) {
			t.Errorf("main.go lacks init's line %q", line)
		}
	}

	// An example is a complete repository, so each has its own copy of these.
	for _, file := range []string{"versions.tf", ".gitignore", ".terraform.lock.hcl"} {
		if !slices.Equal(linesBut(t, filepath.Join(dir, "..", file)), linesBut(t, filepath.Join(source, "examples", "cluster-basic", file))) {
			t.Errorf("%s isn't cluster-basic's", file)
		}
	}

	if name != "cluster-basic" {
		return
	}

	if !slices.Equal(linesBut(t, filepath.Join(dir, "topology.yaml")), linesBut(t, filepath.Join(written, "topology.yaml"))) {
		t.Error("topology.yaml isn't init's")
	}
}

// requirements are the go.mod's module line and what it requires, direct or not, as "<module> <version>" in order.
func requirements(t *testing.T, path string) []string {
	t.Helper()

	var required []string

	for _, line := range linesBut(t, path, "go ", "replace ") {
		line = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(line), "require "), " // indirect")
		if line != "" && line != "(" && line != ")" {
			required = append(required, line)
		}
	}

	slices.Sort(required)

	return required
}

// linesBut are the lines of the file at path that start with none of the prefixes.
func linesBut(t *testing.T, path string, prefixes ...string) []string {
	t.Helper()

	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return slices.DeleteFunc(strings.Split(string(content), "\n"), func(line string) bool {
		return slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(line, p) })
	})
}
