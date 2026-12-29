package seam

import (
	"fmt"
	"io/fs"
	"net/netip"
	"net/url"
	"path"
	"reflect"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
)

// valuePatterns are the files of its root that tofu loads as values without being told to.
var valuePatterns = []string{"terraform.tfvars", "terraform.tfvars.json", "*.auto.tfvars", "*.auto.tfvars.json"}

// providerSource is a provider's name, after its namespace and the registry's host where it has them.
var providerSource = regexp.MustCompile(`^([^/\s]+/){0,2}[^/\s]+$`)

// Facts are what Virga knows about one environment and its machines. An
// environment is a virtual cluster that Virga builds for tests. Virga gives the
// facts to the Write of each [File], which writes an environment file from
// them, and a [Workspace] has them too.
type Facts struct {
	// Name is the name of the environment. The cluster of the environment
	// has a remote of this name in the configuration of the Incus client
	// that Virga writes for a Workspace.
	Name string

	// Address is the URL at which the Incus API of the cluster answers,
	// such as "https://10.71.3.11:8443". Virga finds it anew for each
	// staged copy.
	Address string

	// Domain is the DNS domain of the nodes, as the topology has it.
	Domain string

	// Subnet is the subnet of the environment's test network.
	Subnet netip.Prefix

	// Gateway is the address of the bridge of the test network, which the
	// nodes use as their gateway.
	Gateway netip.Addr

	// Release is the version of the IncusOS release that the environment
	// has.
	Release string

	// Nodes has the facts of each node, in the order of the topology.
	Nodes []Node
}

// Node is what Virga knows about one node of an environment. It is an element
// of the Nodes of [Facts].
type Node struct {
	// Name is the name of the node in the topology.
	Name string

	// Address is the address of the node on the test network.
	Address netip.Addr

	// MAC is the MAC address of the node on the test network.
	MAC string

	// Drives has the path of each drive of the node under /dev/disk/by-id,
	// by the name that the drive has in the topology.
	Drives map[string]string
}

// File is one environment file of a [Manifest]. An environment file has the
// values that differ from one cluster to the next, such as addresses, drives
// and secrets. Virga never copies it from your repository. In each staged copy,
// which is the copy of the repository that Virga runs tofu on, Virga writes the
// file anew.
type File struct {
	// Path is the path of the file, relative to the Root of the manifest.
	// The repository doesn't need a file there. If it has one, the file
	// can't be a directory or a link.
	Path string

	// Write returns the content of the file for one environment, from the
	// facts of that environment. Virga calls it for each staged copy and
	// writes the result with the mode 0600. If Write returns an error, the
	// step that asked for the staged copy gets that error and no workspace.
	// Write can't be nil.
	//
	// Values writes a tfvars file from a Go map, so a Write usually ends
	// with a call of it.
	Write func(Facts) ([]byte, error)
}

// Manifest describes the seam of one repository: where its OpenTofu root is,
// and which files of the root hold the values that a test replaces. Write one
// in the virga/ directory of the repository and give its address to the Seam of
// your [hosaka.cc/virga.Setup]. A setup must have a manifest when one of its
// modules is a [User].
//
// Every path in a manifest is relative and has slashes between its elements. It
// has no "." or ".." element, and no slash at its start or end.
//
// tofu loads some files of its root as values without being told to:
// terraform.tfvars, terraform.tfvars.json, and every file whose name ends in
// .auto.tfvars or .auto.tfvars.json. The manifest must name each of these files
// that git lists in the root, as the placement file or as an environment file.
// Otherwise Virga refuses to make a staged copy, because a test must not run on
// the values of your real cluster.
type Manifest struct {
	// Root is the directory of the OpenTofu root, which is where tofu runs.
	// It is relative to the top of the repository, and "" is the top
	// itself. Git must list a file under it.
	Root string

	// Placement is the path of the placement file, relative to Root, or ""
	// when the repository has none. The placement file says which member of
	// the cluster runs what, with one attribute for each choice, such as
	// app_member = "node-1". It must be a file that git lists, and not a
	// link.
	//
	// Virga copies the placement file as it is. A test can then set
	// attributes in the copy, with a Placement.
	Placement string

	// Environment has the environment files. Virga leaves them out of the
	// staged copy and then writes each one there with its Write. A path can
	// be in the manifest only once.
	Environment []File

	// Providers has the source of each OpenTofu provider that the root and
	// its modules can need, in the form that required_providers has it:
	// "lxc/incus", or with the host of the registry before it. The tofu
	// module of Virga applies nothing when the code or its state needs a
	// provider that Providers doesn't name. Name a provider once its
	// settings come from an environment file.
	Providers []string
}

// Validate returns an error when the manifest is wrong in a way that doesn't
// depend on the files of the repository. Virga calls it before it runs a
// command or a test. It reads no file. It refuses:
//
//   - a Root, a Placement or the Path of an environment file that is not a
//     relative path inside its directory, written in its shortest form
//   - an environment file without a Write
//   - a path that the manifest names twice
//   - a provider that is not a source in the form of required_providers
func (m Manifest) Validate() error {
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
func (m Manifest) Check(entries []Entry) error {
	root := path.Clean(m.Root)

	err := m.checkRealPaths(entries)
	if err != nil {
		return err
	}

	if root != "." && !anyUnder(entries, root) {
		return fmt.Errorf("git lists no file under %s, the seam manifest's root", root)
	}

	if m.Placement != "" {
		err := m.checkPlacement(entries)
		if err != nil {
			return err
		}
	}

	for _, e := range entries {
		if path.Dir(e.Path) == root && holdsValues(e) && !m.isPlacement(e) && !m.isEnvironment(e) {
			return fmt.Errorf("%s holds values and the seam manifest names it neither as an environment file nor as the placement file, so a test would run on it as production has it", e.Path)
		}
	}

	return nil
}

// checkRealPaths refuses a manifest path that goes through a listed link, and an environment file that is a link or a directory.
func (m Manifest) checkRealPaths(entries []Entry) error {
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

func (m Manifest) checkPlacement(entries []Entry) error {
	placement := path.Join(m.Root, m.Placement)

	i := slices.IndexFunc(entries, m.isPlacement)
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

func (m Manifest) isPlacement(e Entry) bool {
	return m.Placement != "" && e.Path == path.Join(m.Root, m.Placement)
}

func (m Manifest) isEnvironment(e Entry) bool {
	return slices.ContainsFunc(m.Environment, func(f File) bool { return e.Path == path.Join(m.Root, f.Path) })
}

// Staged returns the entries that Virga copies into the staged copy. They are
// all of entries but the environment files and the files in the directory
// adapter. adapter is the name of the virga/ directory in the repository, as
// [Locate] returns it.
func (m Manifest) Staged(entries []Entry, adapter string) []Entry {
	var staged []Entry

	for _, e := range entries {
		if !m.isEnvironment(e) && !under(e.Path, adapter) {
			staged = append(staged, e)
		}
	}

	return staged
}

// Packages returns the import path of the package that declares the Write of
// each environment file. The result is sorted and has each path once. Virga
// puts the code of these packages into the key of a layer, which is a saved
// state of an environment, so that a change to a Write makes the layer stale.
func (m Manifest) Packages() []string {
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
