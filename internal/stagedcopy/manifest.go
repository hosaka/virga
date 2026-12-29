package stagedcopy

import (
	"fmt"
	"io/fs"
	"net/url"
	"path"
	"reflect"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"

	"hosaka.cc/virga/seam"
)

// valuePatterns are the files of its root that tofu loads as values without being told to.
var valuePatterns = []string{"terraform.tfvars", "terraform.tfvars.json", "*.auto.tfvars", "*.auto.tfvars.json"}

// providerSource is a provider's name, after its namespace and the registry's host where it has them.
var providerSource = regexp.MustCompile(`^([^/\s]+/){0,2}[^/\s]+$`)

// Validate returns an error when the manifest is wrong in a way that doesn't
// depend on the files of the repository. Virga calls it before it runs a
// command or a test. It reads no file. It refuses:
//
//   - a Root, a Placement or the Path of an environment file that is not a
//     relative path inside its directory, written in its shortest form
//   - an environment file without a Write
//   - a path that the manifest names twice
//   - a provider that is not a source in the form of required_providers
func Validate(m seam.Manifest) error {
	if m.Root != "" && !fs.ValidPath(m.Root) {
		return refusePath("root", m.Root, "the repository")
	}

	if m.Placement != "" && !validFile(m.Placement) {
		return refusePath("placement file", m.Placement, "the root")
	}

	named := []string{m.Placement}

	for _, f := range m.Environment {
		switch {
		case !validFile(f.Path):
			return refusePath("environment file", f.Path, "the root")
		case f.Write == nil:
			return fmt.Errorf("the seam manifest's environment file %s has no Write", f.Path)
		case slices.Contains(named, f.Path):
			return fmt.Errorf("the seam manifest names %s twice", f.Path)
		}

		named = append(named, f.Path)
	}

	for _, source := range m.Providers {
		if !providerSource.MatchString(source) {
			return fmt.Errorf("the seam manifest's provider %q isn't a source as required_providers writes one, such as lxc/incus", source)
		}
	}

	return nil
}

func validFile(p string) bool { return p != "." && fs.ValidPath(p) }

func refusePath(what, p, of string) error {
	clean := path.Clean(p)
	if p != "" && validFile(clean) && clean != p {
		return fmt.Errorf("the seam manifest's %s %q has to be written %q", what, p, clean)
	}

	return fmt.Errorf("the seam manifest's %s %q isn't a path inside %s, relative to it", what, p, of)
}

// Check returns an error when the manifest doesn't fit the files of the
// repository. entries are the files that git lists, from [List]. Check reads no
// file. It refuses:
//
//   - a Root under which git lists no file
//   - a placement file that git doesn't list, or that is a link
//   - an environment file that is a link or a directory
//   - a Root, a placement file or an environment file whose path goes through a
//     link
//   - a file in the Root that tofu loads as values without being told to, and
//     that the manifest names neither as the placement file nor as an
//     environment file
func Check(m seam.Manifest, entries []Entry) error {
	root := path.Clean(m.Root)

	err := checkRealPaths(m, entries)
	if err != nil {
		return err
	}

	if root != "." && !anyUnder(entries, root) {
		return fmt.Errorf("git lists no file under %s, the seam manifest's root", root)
	}

	if m.Placement != "" {
		err := checkPlacement(m, entries)
		if err != nil {
			return err
		}
	}

	for _, e := range entries {
		if path.Dir(e.Path) == root && holdsValues(e) && !isPlacement(m, e) && !isEnvironment(m, e) {
			return fmt.Errorf("%s holds values and the seam manifest names it neither as an environment file nor as the placement file, so a test would run on it as production has it", e.Path)
		}
	}

	return nil
}

// checkRealPaths refuses a manifest path that goes through a listed link, and an environment file that is a link or a directory.
func checkRealPaths(m seam.Manifest, entries []Entry) error {
	paths := []string{path.Clean(m.Root), path.Join(m.Root, m.Placement)}

	for _, f := range m.Environment {
		file := path.Join(m.Root, f.Path)
		if anyUnder(entries, file) {
			return fmt.Errorf("%s is a directory, and the seam manifest names it as an environment file", file)
		}

		isLink := func(e Entry) bool { return e.Path == file && e.Mode == fs.ModeSymlink }
		if slices.ContainsFunc(entries, isLink) {
			return fmt.Errorf("%s is a link, and the seam manifest names real paths", file)
		}

		paths = append(paths, file)
	}

	for _, e := range entries {
		through := func(p string) bool { return e.Mode == fs.ModeSymlink && under(p, e.Path) }

		i := slices.IndexFunc(paths, through)
		if i >= 0 {
			return fmt.Errorf("%s is reached through the link %s, and the seam manifest names real paths", paths[i], e.Path)
		}
	}

	return nil
}

func checkPlacement(m seam.Manifest, entries []Entry) error {
	placement := path.Join(m.Root, m.Placement)

	i := slices.IndexFunc(entries, func(e Entry) bool { return isPlacement(m, e) })
	if i < 0 {
		return fmt.Errorf("git doesn't list %s, the seam manifest's placement file", placement)
	}

	if entries[i].Mode == fs.ModeSymlink {
		return fmt.Errorf("%s, the seam manifest's placement file, is a link and has to be the file itself", placement)
	}

	return nil
}

// under reports a p below dir.
func under(p, dir string) bool { return strings.HasPrefix(p, dir+"/") }

// anyUnder reports an entry below dir, "." for the repository's top.
func anyUnder(entries []Entry, dir string) bool {
	return slices.ContainsFunc(entries, func(e Entry) bool { return dir == "." || under(e.Path, dir) })
}

func holdsValues(e Entry) bool {
	return slices.ContainsFunc(valuePatterns, func(pattern string) bool {
		matched, _ := path.Match(pattern, path.Base(e.Path))

		return matched
	})
}

func isPlacement(m seam.Manifest, e Entry) bool {
	return m.Placement != "" && e.Path == path.Join(m.Root, m.Placement)
}

func isEnvironment(m seam.Manifest, e Entry) bool {
	return slices.ContainsFunc(m.Environment, func(f seam.File) bool { return e.Path == path.Join(m.Root, f.Path) })
}

// Staged returns the entries that Virga copies into the staged copy. They are
// all of entries but the environment files and the files in the directory
// adapter. adapter is the name of the virga/ directory in the repository, as
// [Locate] returns it.
func Staged(m seam.Manifest, entries []Entry, adapter string) []Entry {
	var staged []Entry

	for _, e := range entries {
		if !isEnvironment(m, e) && !under(e.Path, adapter) {
			staged = append(staged, e)
		}
	}

	return staged
}

// Packages returns the import path of the package that declares the Write of
// each environment file. The result is sorted and has each path once. Virga
// puts the code of these packages into the key of a layer, which is a saved
// state of an environment, so that a change to a Write makes the layer stale.
func Packages(m seam.Manifest) []string {
	packages := make([]string, 0, len(m.Environment))
	for _, f := range m.Environment {
		packages = append(packages, packageOf(runtime.FuncForPC(reflect.ValueOf(f.Write).Pointer()).Name()))
	}

	slices.Sort(packages)

	return slices.Compact(packages)
}

// packageOf is the import path in a function's full name, "example.test/x/virga.environment", where the runtime escapes some characters.
func packageOf(function string) string {
	slash := strings.LastIndex(function, "/") + 1
	name, _, _ := strings.Cut(function[slash:], ".")
	pkg := function[:slash] + name

	unescaped, err := url.PathUnescape(pkg)
	if err == nil {
		pkg = unescaped
	}

	info, ok := debug.ReadBuildInfo()
	if pkg == "main" && ok {
		// The linker calls every binary's own package main.
		return info.Path
	}

	return pkg
}
