package seam

import (
	"slices"
)

// Edit is one change to the placement file in a staged copy. Name is the name
// of an attribute of the placement file, and Member is the name of the member
// that the attribute gets as its value. The placement file is the file of your
// repository that says which member of the cluster runs what.
type Edit struct{ Name, Member string }

// Placement collects the changes that a scenario makes to the placement file. A
// scenario is a Go test in the virga/ directory, and the placement file is the
// file that the Placement of the [Manifest] names. A scenario gets a Placement
// in the function that it gives to [hosaka.cc/virga/harness.Cluster.Placement]:
//
//	c.Placement(t, func(p *seam.Placement) {
//		p.Set("app_member", "node-3")
//	})
//
// Virga makes the changes in each staged copy from then on. The file in your
// repository stays as it is. The zero Placement has no change.
type Placement struct{ edits []Edit }

// Set sets the attribute name of the placement file to member, which is the
// name of a member of the cluster. The file must have the attribute already,
// with a string in quotes as its value. Set itself doesn't look at the file.
// Placement of the harness cluster looks at it after the function returned, and
// fails the test when the file can't take a change.
func (p *Placement) Set(name, member string) {
	p.edits = append(p.edits, Edit{Name: name, Member: member})
}

// Edits returns the changes in the order of the calls of [Placement.Set]. The
// result is a copy.
func (p *Placement) Edits() []Edit { return slices.Clone(p.edits) }
