package adapter_test

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclparse"
)

// kept is what an example may have beside what init writes.
type kept struct {
	Main    []string // main.go's own lines, in their order
	Modules []string // the modules it adds, as main.go writes them
	Layers  []string // the layers it adds
}

// problems are where the example's directory virga/ at dir differs from written, init's, beyond k.
func problems(t *testing.T, written, dir string, k kept) []string {
	t.Helper()

	return slices.Concat(
		mainProblems(linesBut(t, filepath.Join(written, "main.go")), linesBut(t, filepath.Join(dir, "main.go")), k),
		scenarioProblems(linesBut(t, filepath.Join(written, "cluster_test.go")), linesBut(t, filepath.Join(dir, "cluster_test.go"))),
		valueProblems(t, filepath.Dir(dir)),
	)
}

// mainProblems are where the example's main.go differs from init's, beyond k.
func mainProblems(written, example []string, k kept) []string {
	// The example's package comment is one of its own lines, in place of init's.
	want := written[slices.IndexFunc(written, func(line string) bool { return strings.HasPrefix(line, "package ") }):]
	got := without(example, k.Main)

	return slices.Concat(
		listProblems(want, got, "\tModules: ", "module", k.Modules),
		listProblems(want, got, "\tLayers: ", "layer", k.Layers),
		lineProblems(want, got),
	)
}

// listProblems compares the elements of the list on the line with the prefix. It gives got's line want's text when both order the elements they share alike, so that lineProblems doesn't name it again.
func listProblems(want, got []string, prefix, kind string, added []string) (found []string) {
	hasPrefix := func(line string) bool { return strings.HasPrefix(line, prefix) }

	w, g := slices.IndexFunc(want, hasPrefix), slices.IndexFunc(got, hasPrefix)
	if w < 0 || g < 0 {
		return nil
	}

	wanted, has := elements(want[w]), elements(got[g])

	for _, e := range beyond(wanted, has) {
		found = append(found, fmt.Sprintf("main.go lacks init's %s %s", kind, e))
	}

	for _, e := range beyond(has, slices.Concat(wanted, added)) {
		found = append(found, fmt.Sprintf("main.go has the %s %s, which init doesn't write", kind, e))
	}

	if slices.Equal(beyond(wanted, beyond(wanted, has)), beyond(has, beyond(has, wanted))) {
		got[g] = want[w]
	}

	return found
}

// elements are those of the slice literal that ends a field's line.
func elements(line string) []string {
	_, list, _ := strings.Cut(line, "{")

	return strings.Split(strings.TrimSuffix(list, "},"), ", ")
}

// lineProblems are the lines got has and lacks, or else the first one that is in another place than in want.
func lineProblems(want, got []string) (found []string) {
	for _, line := range beyond(got, want) {
		found = append(found, fmt.Sprintf("main.go has the line %q, which init doesn't write", line))
	}

	for _, line := range beyond(want, got) {
		found = append(found, fmt.Sprintf("main.go lacks init's line %q", line))
	}

	if len(found) == 0 && !slices.Equal(got, want) {
		at := 0
		for got[at] == want[at] {
			at++
		}

		found = append(found, fmt.Sprintf("main.go has init's line %q in another place", want[at]))
	}

	return found
}

// without are the lines but for own's, each taken once and in order.
func without(lines, own []string) []string {
	rest, from := slices.Clone(lines), 0

	for _, line := range own {
		at := slices.Index(rest[from:], line)
		if at >= 0 {
			from += at
			rest = slices.Delete(rest, from, from+1)
		}
	}

	return rest
}

// beyond are those of a that b doesn't have, each of b's counted once.
func beyond(a, b []string) (rest []string) {
	left := slices.Clone(b)

	for _, s := range a {
		at := slices.Index(left, s)
		if at >= 0 {
			left = slices.Delete(left, at, at+1)
		} else {
			rest = append(rest, s)
		}
	}

	return rest
}

// scenarioProblems are init's lines of cluster_test.go that the example's doesn't have in init's order.
func scenarioProblems(written, example []string) (found []string) {
	// Init's line starts the harness at its own layer, an example at any.
	const start = "harness.Start(t, setup, "

	at := 0

	for _, line := range written {
		line = strings.TrimSpace(line)

		before, _, starts := strings.Cut(line, start)
		if starts {
			line = before + start
		}

		imports := strings.HasPrefix(line, `"`)
		heads := strings.HasPrefix(line, "//go:build ") || strings.HasPrefix(line, "package ")

		if !starts && !imports && !heads && line != "c.Check(t, cluster.Healthy)" {
			continue
		}

		next := slices.IndexFunc(example[at:], func(l string) bool {
			l = strings.TrimSpace(l)

			return l == line || starts && strings.HasPrefix(l, line)
		})
		if next < 0 {
			found = append(found, fmt.Sprintf("cluster_test.go lacks init's line %q", line))

			continue
		}

		at += next + 1
	}

	return found
}

// valueProblems are where the values files in root and its variables.tf don't match.
func valueProblems(t *testing.T, root string) (found []string) {
	t.Helper()

	parser := hclparse.NewParser()
	parse := func(path string) hcl.Body {
		file, diags := parser.ParseHCLFile(path)
		if diags.HasErrors() {
			t.Fatal(diags)
		}

		return file.Body
	}

	declarations, _, diags := parse(filepath.Join(root, "variables.tf")).PartialContent(&hcl.BodySchema{
		Blocks: []hcl.BlockHeaderSchema{{Type: "variable", LabelNames: []string{"name"}}},
	})
	if diags.HasErrors() {
		t.Fatal(diags)
	}

	var files []string

	for _, pattern := range []string{"*.auto.tfvars", "*.auto.tfvars.example"} {
		matches, err := filepath.Glob(filepath.Join(root, pattern))
		if err != nil {
			t.Fatal(err)
		}

		files = append(files, matches...)
	}

	// A file with an .example beside it is a person's own copy of that one.
	files = slices.DeleteFunc(files, func(file string) bool {
		_, err := os.Stat(file + ".example")

		return err == nil
	})

	slices.Sort(files)

	setIn := map[string][]string{}

	for _, file := range files {
		values, diags := parse(file).JustAttributes()
		if diags.HasErrors() {
			t.Fatal(diags)
		}

		for _, name := range slices.Sorted(maps.Keys(values)) {
			setIn[name] = append(setIn[name], filepath.Base(file))
		}
	}

	declared := map[string]bool{}

	for _, block := range declarations.Blocks {
		name := block.Labels[0]
		declared[name] = true

		variable, _, diags := block.Body.PartialContent(&hcl.BodySchema{Attributes: []hcl.AttributeSchema{{Name: "default"}}})
		if diags.HasErrors() {
			t.Fatal(diags)
		}

		switch {
		case len(setIn[name]) > 1:
			found = append(found, fmt.Sprintf("%s is set in %s", name, strings.Join(setIn[name], " and ")))
		case len(setIn[name]) == 0 && variable.Attributes["default"] == nil:
			found = append(found, "no values file sets the variable "+name)
		}
	}

	for _, name := range slices.Sorted(maps.Keys(setIn)) {
		if !declared[name] {
			found = append(found, fmt.Sprintf("%s sets %s, which variables.tf doesn't declare", strings.Join(setIn[name], " and "), name))
		}
	}

	return found
}

// TestProblemsNamesWhatFellBehind changes one thing in a copy of init's output or of cluster-basic, and wants that named.
func TestProblemsNamesWhatFellBehind(t *testing.T) {
	const name = "cluster-basic"

	source := checkout(t, goTool(t))
	initial := initFor(t, source, name)

	for _, c := range []struct {
		name string
		file string // in the copy, which has init's directory in written/ and the example in example/
		old  string
		new  string
		want string
	}{
		{
			name: "a line init lacks", file: "example/virga/main.go",
			old: "virga.Run(setup) }\n", new: "virga.Run(setup) }\nvar old = 1\n",
			want: `main.go has the line "var old = 1", which init doesn't write`,
		},
		{
			name: "a module init gained", file: "written/main.go",
			old: "cluster.Module{}}", new: "cluster.Module{}, ovn.Module{}}",
			want: "main.go lacks init's module ovn.Module{}",
		},
		{
			name: "a layer init gained", file: "written/main.go",
			old: "{cluster.Clustered}", new: "{cluster.Clustered, cluster.Joined}",
			want: "main.go lacks init's layer cluster.Joined",
		},
		{
			name: "init's lines swapped", file: "example/virga/main.go",
			old:  "\t\"hosaka.cc/virga/cluster\"\n\t\"hosaka.cc/virga/incusos\"\n",
			new:  "\t\"hosaka.cc/virga/incusos\"\n\t\"hosaka.cc/virga/cluster\"\n",
			want: `main.go has init's line "\t\"hosaka.cc/virga/cluster\"" in another place`,
		},
		{
			name: "a scenario without the health check", file: "example/virga/cluster_test.go",
			old: "\tc.Check(t, cluster.Healthy)\n", new: "",
			want: `cluster_test.go lacks init's line "c.Check(t, cluster.Healthy)"`,
		},
		{
			name: "a variable no file sets", file: "example/secrets.auto.tfvars.example",
			old: "app_token = ", new: "# app_token = ",
			want: "no values file sets the variable app_token",
		},
		{
			name: "a value without its variable", file: "example/environment.auto.tfvars",
			old: "members = ", new: "extra = 1\nmembers = ",
			want: "environment.auto.tfvars sets extra, which variables.tf doesn't declare",
		},
		{
			name: "a variable set twice", file: "example/environment.auto.tfvars",
			old: "members = ", new: "app_token = \"x\"\nmembers = ",
			want: "app_token is set in environment.auto.tfvars and secrets.auto.tfvars.example",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			written, example := filepath.Join(dir, "written"), filepath.Join(dir, "example")

			copyDir(t, written, initial)
			copyDir(t, example, filepath.Join(source, "examples", name))
			replaceIn(t, filepath.Join(dir, c.file), c.old, c.new)

			got := problems(t, written, filepath.Join(example, "virga"), examples[name])
			if !slices.Equal(got, []string{c.want}) {
				t.Errorf("problems() = %q, want %q alone", got, c.want)
			}
		})
	}
}

// TestProblemsLeavesAPersonsCopy makes the copy of a values file that an example's note asks for, which is no problem.
func TestProblemsLeavesAPersonsCopy(t *testing.T) {
	const name = "cluster-basic"

	source := checkout(t, goTool(t))
	example := filepath.Join(t.TempDir(), "example")

	copyDir(t, example, filepath.Join(source, "examples", name))

	content, err := os.ReadFile(filepath.Join(example, "secrets.auto.tfvars.example"))
	if err != nil {
		t.Fatal(err)
	}

	err = os.WriteFile(filepath.Join(example, "secrets.auto.tfvars"), content, 0o600)
	if err != nil {
		t.Fatal(err)
	}

	got := problems(t, initFor(t, source, name), filepath.Join(example, "virga"), examples[name])
	if len(got) != 0 {
		t.Errorf("problems() = %q, want none", got)
	}
}

// copyDir copies the directory from to the new directory to.
func copyDir(t *testing.T, to, from string) {
	t.Helper()

	err := os.CopyFS(to, os.DirFS(from))
	if err != nil {
		t.Fatal(err)
	}
}

// replaceIn replaces old, which the file at path has to have, with the text given.
func replaceIn(t *testing.T, path, old, with string) {
	t.Helper()

	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(content), old) {
		t.Fatalf("%s lacks %q", path, old)
	}

	err = os.WriteFile(path, []byte(strings.Replace(string(content), old, with, 1)), 0o644)
	if err != nil {
		t.Fatal(err)
	}
}
