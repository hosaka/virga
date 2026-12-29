// Package seam has the seam, which is the one way in which Virga gives the
// OpenTofu code of your repository its inputs in a test.
//
// A test never runs tofu in your repository. Virga makes a copy of the
// repository, called the staged copy, and a module such as
// [hosaka.cc/virga/tofu] runs tofu there on an environment, which is a virtual
// cluster that Virga builds for tests. Virga copies your code as it is. But the
// values that the code gets for your real cluster are wrong for a virtual one,
// so the files that hold values get into a test in two other ways:
//
//   - An environment file has the values that differ from one cluster to the
//     next, such as addresses, drives and secrets. Virga never copies it. A
//     function of yours writes it for each staged copy, from the [Facts] of the
//     environment.
//   - The placement file says which member of the cluster runs what. Virga
//     copies it, and a test can change it in the copy with a [Placement].
//
// # What a module author does
//
// Write a [Manifest] in the virga/ directory of your repository. It names the
// environment files and the placement file. Then give it to the Seam of your
// [hosaka.cc/virga.Setup]:
//
//	var seamManifest = seam.Manifest{
//		Placement: "placement.auto.tfvars",
//		Providers: []string{"lxc/incus"},
//		Environment: []seam.File{
//			{Path: "environment.auto.tfvars", Write: environment},
//		},
//	}
//
//	func environment(f seam.Facts) ([]byte, error) {
//		return seam.Values(map[string]any{"remote": f.Name})
//	}
//
// Read [Manifest] first, and then [Facts] and [Values].
//
// If a module of your own works on the staged copy, the module implements
// [User], and its steps get a [Workspace]. Read those two for such a module.
//
// # The staged copy
//
// Virga builds the staged copy from the files that git lists for the
// repository. These are the files that git tracks and the files that git
// doesn't ignore, as they are in the working tree, so the copy has the changes
// that you didn't commit yet. Virga never opens a file that git ignores. It
// leaves out the environment files and the virga/ directory. The repository
// must be in a git checkout, and it can't have a submodule or another
// repository inside it.
package seam

import (
	"net/netip"
)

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
