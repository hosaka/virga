package seam

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/zclconf/go-cty/cty"
	ctyjson "github.com/zclconf/go-cty/cty/json"
)

// Values is a tfvars file of v, its attributes sorted by name.
func Values(v map[string]any) ([]byte, error) {
	file := hclwrite.NewEmptyFile()

	for _, name := range slices.Sorted(maps.Keys(v)) {
		if !hclsyntax.ValidIdentifier(name) {
			return nil, fmt.Errorf("%q can't name a value", name)
		}

		value, err := throughJSON(v[name])
		if err != nil {
			return nil, fmt.Errorf("value %s: %w", name, err)
		}

		file.Body().SetAttributeRaw(name, quoteFor(hclwrite.TokensForValue(value)))
	}

	return file.Bytes(), nil
}

// quoteFor quotes the map key for, which unquoted starts a for expression.
func quoteFor(tokens hclwrite.Tokens) hclwrite.Tokens {
	quoted := make(hclwrite.Tokens, 0, len(tokens))

	for _, token := range tokens {
		if token.Type == hclsyntax.TokenIdent && string(token.Bytes) == "for" {
			quoted = append(quoted, hclwrite.TokensForValue(cty.StringVal("for"))...)
		} else {
			quoted = append(quoted, token)
		}
	}

	return quoted
}

// throughJSON is v as tofu would read it from JSON.
func throughJSON(v any) (cty.Value, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return cty.NilVal, err
	}

	implied, err := ctyjson.ImpliedType(data)
	if err != nil {
		return cty.NilVal, err
	}

	return ctyjson.Unmarshal(data, implied)
}
