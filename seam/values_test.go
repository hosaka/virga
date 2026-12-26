package seam_test

import (
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2/hclparse"
	"github.com/zclconf/go-cty/cty"

	"hosaka.cc/virga/seam"
)

// evaluate is the attributes of a tfvars file as one object.
func evaluate(t *testing.T, content []byte) cty.Value {
	t.Helper()

	file, diags := hclparse.NewParser().ParseHCL(content, "x.auto.tfvars")
	if diags.HasErrors() {
		t.Fatalf("parsing %s: %v", content, diags)
	}

	attributes, diags := file.Body.JustAttributes()
	if diags.HasErrors() {
		t.Fatal(diags)
	}

	values := map[string]cty.Value{}

	for name, a := range attributes {
		value, diags := a.Expr.Value(nil)
		if diags.HasErrors() {
			t.Fatal(diags)
		}

		values[name] = value
	}

	return cty.ObjectVal(values)
}

func TestValues(t *testing.T) {
	out, err := seam.Values(map[string]any{
		"members": []string{"node-1"},
		"cluster": map[string]string{"remote": "x"},
		"n":       3,
		"token":   `a"${b}`,
	})
	must(t, err)

	got := evaluate(t, out)

	want := cty.ObjectVal(map[string]cty.Value{
		"cluster": cty.ObjectVal(map[string]cty.Value{"remote": cty.StringVal("x")}),
		"members": cty.TupleVal([]cty.Value{cty.StringVal("node-1")}),
		"n":       cty.NumberIntVal(3),
		"token":   cty.StringVal(`a"${b}`),
	})

	if !got.RawEquals(want) {
		t.Errorf("values = %#v, want %#v", got, want)
	}

	text := string(out)
	if strings.Index(text, "cluster") > strings.Index(text, "members") || !strings.Contains(text, "= 3\n") {
		t.Errorf("file = %s", text)
	}

	_, err = seam.Values(map[string]any{"a b": 1})
	wantError(t, err, `"a b" can't name a value`)
}

func TestValuesTakeAKeyNamedFor(t *testing.T) {
	one := cty.NumberIntVal(1)

	tests := map[string]struct {
		value any
		want  cty.Value
	}{
		"in a map": {
			map[string]any{"for": 1, "a": 2},
			cty.ObjectVal(map[string]cty.Value{"for": one, "a": cty.NumberIntVal(2)}),
		},
		"first in a map": {
			map[string]any{"for": 1, "x": 2},
			cty.ObjectVal(map[string]cty.Value{"for": one, "x": cty.NumberIntVal(2)}),
		},
		"in a map in a list": {
			[]any{map[string]any{"for": 1}},
			cty.TupleVal([]cty.Value{cty.ObjectVal(map[string]cty.Value{"for": one})}),
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			out, err := seam.Values(map[string]any{"v": tc.value})
			must(t, err)

			want := cty.ObjectVal(map[string]cty.Value{"v": tc.want})
			got := evaluate(t, out)
			if !got.RawEquals(want) {
				t.Errorf("values = %#v, want %#v", got, want)
			}
		})
	}
}
