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

// Values returns the content of a tfvars file that gives each key of v its
// value. The attributes are sorted by name. Call it in the Write of a [File]:
//
//	return seam.Values(map[string]any{
//		"remote":  f.Name,
//		"address": f.Address,
//		"lan":     map[string]any{"prefix": f.Subnet.Bits()},
//	})
//
// Values encodes each value to JSON first, and then writes it as tofu reads
// that JSON. So a value can be anything that [encoding/json] encodes, and a
// struct gets the names of its JSON tags.
//
// Values returns an error when a key is not a valid HCL identifier, and when a
// value doesn't encode to JSON.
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
