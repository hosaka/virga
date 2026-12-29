package stagedcopy

import (
	"fmt"
	"slices"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/zclconf/go-cty/cty"

	"hosaka.cc/virga/seam"
)

// CheckEdits returns an error when one of edits can't be made in a placement
// file. file is the content of the placement file, and name is its path, which
// the error names. CheckEdits changes nothing.
//
// It refuses a file that isn't valid HCL, an attribute that the file doesn't
// have, and an attribute whose value is anything but one string in quotes
// without an expression in it.
func CheckEdits(name string, file []byte, edits []seam.Edit) error {
	_, err := edit(name, file, edits)

	return err
}

// edit is the content of the placement file name with the edits made.
func edit(name string, content []byte, edits []seam.Edit) ([]byte, error) {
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
