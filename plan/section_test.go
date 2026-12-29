package plan_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga/plan"
)

func TestSections(t *testing.T) {
	p := plan.New(nil)
	p.Note("before all")
	p.Step(plan.Step{Name: "s0", Do: do})
	p.Section("node-1")
	p.Step(plan.Step{Name: "s1", Do: do})
	p.Section("empty")
	p.Section("node-2")
	p.Note("moves 2", "a", "b")
	p.Step(plan.Step{Name: "s2", Do: do})
	p.Step(plan.Step{Name: "s3", Do: do})

	var got []string

	for _, s := range p.Sections() {
		var parts []string
		for _, n := range s.Notes {
			parts = append(parts, n.String())
		}

		for _, e := range s.Entries {
			parts = append(parts, e.Name())
		}

		got = append(got, fmt.Sprintf("%s(%s)", s.Title, strings.Join(parts, "; ")))
	}

	want := []string{"(before all; s0)", "node-1(s1)", "node-2(moves 2: a, b; s2; s3)"}
	if !slices.Equal(got, want) {
		t.Errorf("Sections() = %q, want %q", got, want)
	}

	var entries []string
	for _, e := range p.Entries() {
		entries = append(entries, e.Name())
	}

	if !slices.Equal(entries, []string{"s0", "s1", "s2", "s3"}) {
		t.Errorf("Entries() = %v, want those of every section in order", entries)
	}

	if !slices.Equal(p.Notes(), []string{"before all", "moves 2: a, b"}) {
		t.Errorf("Notes() = %q, want those of every section in order", p.Notes())
	}
}

func TestSummaries(t *testing.T) {
	p := plan.New(nil)
	p.Summary("updates 3 members")
	p.Caution("stops halfway")

	want := []plan.Summary{{Text: "updates 3 members"}, {Text: "stops halfway", Caution: true}}
	if !slices.Equal(p.Summaries(), want) {
		t.Errorf("Summaries() = %v, want %v", p.Summaries(), want)
	}
}
