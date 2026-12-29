package seam

import (
	"fmt"
	"slices"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/zclconf/go-cty/cty"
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

// CheckEdits returns an error when one of edits can't be made in a placement
// file. file is the content of the placement file, and name is its path, which
// the error names. CheckEdits changes nothing.
//
// It refuses a file that isn't valid HCL, an attribute that the file doesn't
// have, and an attribute whose value is anything but one string in quotes
// without an expression in it.
func CheckEdits(name string, file []byte, edits []Edit) error {
	_, err := edit(name, file, edits)

	return err
}

// edit is the content of the placement file name with the edits made.
func edit(name string, content []byte, edits []Edit) ([]byte, error) {
	file, diags := hclwrite.ParseConfig(content, name, hcl.InitialPos)
	if diags.HasErrors() {
		return nil, fmt.Errorf("parsing the placement file: %w", diags)
	}

	for _, e := range edits {
		attribute := file.Body().GetAttribute(e.Name)
		if attribute == nil {
			return nil, fmt.Errorf("%s has no attribute %s to set", name, e.Name)
		}

		if !isQuotedString(attribute.Expr().BuildTokens(nil)) {
			return nil, fmt.Errorf("the attribute %s in %s is not a string", e.Name, name)
		}

		file.Body().SetAttributeValue(e.Name, cty.StringVal(e.Member))
	}

	return file.Bytes(), nil
}

// isQuotedString reports an expression that is one string in quotes, with nothing to evaluate in it.
func isQuotedString(expression hclwrite.Tokens) bool {
	last := len(expression) - 1
	if last < 1 || expression[0].Type != hclsyntax.TokenOQuote || expression[last].Type != hclsyntax.TokenCQuote {
		return false
	}

	return !slices.ContainsFunc(expression[1:last], func(t *hclwrite.Token) bool { return t.Type != hclsyntax.TokenQuotedLit })
}
