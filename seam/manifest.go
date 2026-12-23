package seam

import (
	"fmt"
	"io/fs"
	"net/netip"
	"path"
	"reflect"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
)

// valuePatterns are the files of its root that tofu loads as values without being told to.
var valuePatterns = []string{"terraform.tfvars", "terraform.tfvars.json", "*.auto.tfvars", "*.auto.tfvars.json"}

// Facts are what an environment's machines have, which the environment files are written from.
type Facts struct {
	Name    string // the environment's, and its cluster's remote in the client configuration
	Address string // where the cluster's API answers, "https://10.71.3.11:8443"
	Domain  string
	Subnet  netip.Prefix
	Gateway netip.Addr
	Release string
	Nodes   []Node // in topology order
}

// Node is one machine's facts.
type Node struct {
	Name    string
	Address netip.Addr
	MAC     string
	Drives  map[string]string // the topology's drive name to its /dev/disk/by-id path
}

// File is an environment file: left out of the staged copy, and written there from the facts.
type File struct {
	Path  string // relative to the root
	Write func(Facts) ([]byte, error)
}

// Manifest is a repository's seam.
type Manifest struct {
	Root        string // where the tool runs, relative to the repository, "" for its top
	Placement   string // the placement file, relative to the root, "" for none
	Environment []File
}

// Validate refuses what is wrong with the manifest whatever the repository holds.
func (m Manifest) Validate() error {
	if m.Root != "" && !fs.ValidPath(m.Root) {
		return notInside("root", m.Root, "the repository")
	}

	if m.Placement != "" && !validFile(m.Placement) {
		return notInside("placement file", m.Placement, "the root")
	}

	named := []string{m.Placement}

	for _, f := range m.Environment {
		switch {
		case !validFile(f.Path):
			return notInside("environment file", f.Path, "the root")
		case f.Write == nil:
			return fmt.Errorf("the seam manifest's environment file %s has no Write", f.Path)
		case slices.Contains(named, f.Path):
			return fmt.Errorf("the seam manifest names %s twice", f.Path)
		}

		named = append(named, f.Path)
	}

	return nil
}

func validFile(p string) bool { return p != "." && fs.ValidPath(p) }

func notInside(what, p, of string) error {
	return fmt.Errorf("the seam manifest's %s %q isn't a path inside %s, relative to it and without . or .. in it", what, p, of)
}

// Check refuses a list of the repository's files that the manifest doesn't fit.
func (m Manifest) Check(entries []Entry) error {
	root, placement := path.Clean(m.Root), path.Join(m.Root, m.Placement)

	inRoot := func(e Entry) bool { return strings.HasPrefix(e.Path, root+"/") }
	if root != "." && !slices.ContainsFunc(entries, inRoot) {
		return fmt.Errorf("git lists no file under %s, the seam manifest's root", root)
	}

	isPlacement := func(e Entry) bool { return e.Path == placement }
	if m.Placement != "" && !slices.ContainsFunc(entries, isPlacement) {
		return fmt.Errorf("git doesn't list %s, the seam manifest's placement file", placement)
	}

	for _, e := range entries {
		if path.Dir(e.Path) == root && holdsValues(e) && !isPlacement(e) && !m.writes(e) {
			return fmt.Errorf("%s holds values and the seam manifest names it neither as an environment file nor as the placement file, so a test would run on it as production has it", e.Path)
		}
	}

	return nil
}

func holdsValues(e Entry) bool {
	return slices.ContainsFunc(valuePatterns, func(pattern string) bool {
		matched, _ := path.Match(pattern, path.Base(e.Path))

		return matched
	})
}

// writes reports an entry that is one of the environment files.
func (m Manifest) writes(e Entry) bool {
	return slices.ContainsFunc(m.Environment, func(f File) bool { return e.Path == path.Join(m.Root, f.Path) })
}

// Staged is the entries that are copied: all but the environment files and what is in the adapter's directory.
func (m Manifest) Staged(entries []Entry, adapter string) []Entry {
	var staged []Entry

	for _, e := range entries {
		if !m.writes(e) && !strings.HasPrefix(e.Path, adapter+"/") {
			staged = append(staged, e)
		}
	}

	return staged
}

// Packages is the import path of the package of each environment file's writer, each once, sorted.
func (m Manifest) Packages() []string {
	packages := make([]string, 0, len(m.Environment))
	for _, f := range m.Environment {
		packages = append(packages, packageOf(runtime.FuncForPC(reflect.ValueOf(f.Write).Pointer()).Name()))
	}

	slices.Sort(packages)

	return slices.Compact(packages)
}

// packageOf is the import path in a function's full name, "example.test/x/virga.environment".
func packageOf(function string) string {
	slash := strings.LastIndex(function, "/") + 1
	name, _, _ := strings.Cut(function[slash:], ".")
	pkg := function[:slash] + name

	info, ok := debug.ReadBuildInfo()
	if pkg == "main" && ok {
		// The linker calls every binary's own package main.
		return info.Path
	}

	return pkg
}
