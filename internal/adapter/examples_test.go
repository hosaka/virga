package adapter_test

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga/internal/adapter"
)

// examples are the examples by name. One that is missing fails the test.
var examples = map[string]kept{
	"cluster-basic": {
		Main: []string{
			"// This is the setup of Virga for this repository: its modules, its topology, the layers its tests start from, and the files that Virga fills in for a test.",
			"\t\"hosaka.cc/virga/tofu\"",
			"// platform is the cluster with the repository's root applied.",
			`var platform = layer.New("platform", cluster.Clustered, tofu.Apply.With(tofu.ApplyArgs{}))`,
			"",
			"\tSeam:     &seamManifest,",
		},
		Modules: []string{"tofu.Module{}"},
		Layers:  []string{"platform"},
	},
	"cluster-linstor": {
		Main: []string{
			"// This is the setup of Virga for this repository: its modules, its topology, the layers its tests start from, and the files that Virga fills in for a test.",
			"\t\"cluster-linstor/virga/controller\"",
			"",
			"\t\"hosaka.cc/virga/linstor\"",
			"\t\"hosaka.cc/virga/tofu\"",
			"// platform is the cluster with the repository's root applied.",
			`var platform = layer.New("platform", cluster.Clustered, controller.Setup.With(controller.SetupArgs{}))`,
			"",
			"\tSeam:     &seamManifest,",
		},
		Modules: []string{"linstor.Module{}", "tofu.Module{}", "controller.Module{}"},
		Layers:  []string{"platform"},
	},
	"cluster-ovn": {
		Main: []string{
			"// This is the setup of Virga for this repository: its modules, its topology, the layers its tests start from, and the files that Virga fills in for a test.",
			"\t\"cluster-ovn/virga/centrals\" // this repository's own module",
			"",
			"\t\"hosaka.cc/virga/ovn\"",
			"\t\"hosaka.cc/virga/tofu\"",
			"// platform is the cluster with OVN up and the repository's root applied.",
			`var platform = layer.New("platform", cluster.Clustered, centrals.Setup.With(centrals.SetupArgs{}))`,
			"",
			"\tSeam:     &seamManifest,",
		},
		Modules: []string{"ovn.Module{}", "tofu.Module{}", "centrals.Module{}"},
		Layers:  []string{"platform"},
	},
}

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

// keepsWhatInitWrites fails the test unless the example's directory dir has init's go.mod but for its replace line, the running toolchain's go line, requirements that Virga's own go.mod has at the same version, and which of them are direct, none of the example's problems, cluster-basic's copy of the files all examples share, and for cluster-basic init's topology.yaml.
func keepsWhatInitWrites(t *testing.T, source, dir, name string) {
	t.Helper()

	k, ok := examples[name]
	if !ok {
		t.Fatalf("examples has no entry for %s", name)
	}

	written := initFor(t, source, name)

	want, got := requirements(t, filepath.Join(written, "go.mod")), requirements(t, filepath.Join(dir, "go.mod"))
	virgas := requirements(t, filepath.Join(source, "go.mod"))

	got = slices.DeleteFunc(got, func(line string) bool { return !slices.Contains(want, line) && slices.Contains(virgas, line) })

	if !slices.Equal(got, want) {
		t.Errorf("go.mod has the lines\n%s\nwant init's\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	for _, problem := range problems(t, written, dir, k) {
		t.Error(problem)
	}

	// An example is a complete repository, so each has its own copy of these.
	for _, file := range []string{"versions.tf", ".gitignore", ".terraform.lock.hcl"} {
		if !slices.Equal(linesBut(t, filepath.Join(dir, "..", file)), linesBut(t, filepath.Join(source, "examples", "cluster-basic", file))) {
			t.Errorf("%s isn't cluster-basic's", file)
		}
	}

	// Nobody runs init in an example, so its .gitignore has init's lines already.
	ignored := linesBut(t, filepath.Join(dir, "..", ".gitignore"))
	for _, line := range linesBut(t, filepath.Join(written, "..", ".gitignore")) {
		if !slices.Contains(ignored, line) {
			t.Errorf(".gitignore lacks init's line %q", line)
		}
	}

	if name != "cluster-basic" {
		return
	}

	if !slices.Equal(linesBut(t, filepath.Join(dir, "topology.yaml")), linesBut(t, filepath.Join(written, "topology.yaml"))) {
		t.Error("topology.yaml isn't init's")
	}
}

// initFor is the virga directory init writes for the name, with Virga replaced by the checkout at source.
func initFor(t *testing.T, source, name string) string {
	t.Helper()

	in := t.TempDir()

	var stderr bytes.Buffer

	err := adapter.Init(t.Context(), adapter.InitOptions{In: in, Name: name, Replace: source, Stderr: &stderr})
	if err != nil {
		t.Fatalf("Init() = %v\n%s", err, &stderr)
	}

	return filepath.Join(in, "virga")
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
