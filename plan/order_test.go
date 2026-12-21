package plan_test

import (
	"slices"
	"testing"

	"hosaka.cc/virga/plan"
)

func TestOrder(t *testing.T) {
	abc := []string{"a", "b", "c"}

	for _, tc := range []struct {
		name        string
		preferred   []string
		constraints []plan.Before
		want        []string
	}{
		{"no constraint", abc, nil, abc},
		{"c before a", abc, []plan.Before{{First: "c", Then: "a"}}, []string{"b", "c", "a"}},
		{"c before b before a", abc, []plan.Before{{First: "c", Then: "b"}, {First: "b", Then: "a"}}, []string{"c", "b", "a"}},
		{"a member preferred lacks", abc, []plan.Before{{First: "z", Then: "a"}, {First: "a", Then: "z"}}, abc},
		{"the same constraint twice", []string{"a", "b"}, []plan.Before{{First: "b", Then: "a"}, {First: "b", Then: "a"}}, []string{"b", "a"}},
	} {
		got, err := plan.Order(tc.preferred, tc.constraints)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%s: Order() = %v, %v, want %v", tc.name, got, err, tc.want)
		}
	}
}

func TestOrderRefusesContradictions(t *testing.T) {
	abc := []string{"a", "b", "c"}

	for _, tc := range []struct {
		name        string
		preferred   []string
		constraints []plan.Before
		want        string
	}{
		{
			"a before b before a", abc,
			[]plan.Before{{First: "a", Then: "b", Why: "x"}, {First: "b", Then: "a", Why: "y"}},
			"the order among members can't hold: a before b (x), b before a (y)",
		},
		{"a before a", abc, []plan.Before{{First: "a", Then: "a", Why: "z"}}, "the order among members can't hold: a before a (z)"},
		{"a listed twice", []string{"a", "b", "a"}, nil, "member a is listed twice"},
	} {
		_, err := plan.Order(tc.preferred, tc.constraints)
		if err == nil || err.Error() != tc.want {
			t.Errorf("%s: Order() = %v, want %q", tc.name, err, tc.want)
		}
	}
}
