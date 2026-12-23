package seam_test

import (
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"hosaka.cc/virga/seam"
)

func TestValues(t *testing.T) {
	out, err := seam.Values(map[string]any{
		"members": []string{"node-1"},
		"cluster": map[string]string{"remote": "x"},
		"n":       3,
		"token":   `a"${b}`,
	})
	must(t, err)

	file, diags := hclsyntax.ParseConfig(out, "x.auto.tfvars", hcl.InitialPos)
	if diags.HasErrors() {
		t.Fatalf("parsing %s: %v", out, diags)
	}

	attributes, diags := file.Body.JustAttributes()
	if diags.HasErrors() {
		t.Fatal(diags)
	}

	got := map[string]cty.Value{}

	for name, a := range attributes {
		value, diags := a.Expr.Value(nil)
		if diags.HasErrors() {
			t.Fatal(diags)
		}

		got[name] = value
	}

	want := cty.ObjectVal(map[string]cty.Value{
		"cluster": cty.ObjectVal(map[string]cty.Value{"remote": cty.StringVal("x")}),
		"members": cty.TupleVal([]cty.Value{cty.StringVal("node-1")}),
		"n":       cty.NumberIntVal(3),
		"token":   cty.StringVal(`a"${b}`),
	})

	if !cty.ObjectVal(got).RawEquals(want) {
		t.Errorf("values = %#v, want %#v", got, want)
	}

	text := string(out)
	if strings.Index(text, "cluster") > strings.Index(text, "members") || !strings.Contains(text, "= 3\n") {
		t.Errorf("file = %s", text)
	}

	_, err = seam.Values(map[string]any{"a b": 1})
	wantError(t, err, `"a b" can't name a value`)
}
