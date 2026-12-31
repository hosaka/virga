package module_test

import (
	"context"
	"slices"
	"strconv"
	"testing"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

func twoNodes() *model.Cluster {
	return &model.Cluster{Nodes: map[string]model.Node{"node-2": {}, "node-1": {}}}
}

func column(header, prefix string) module.Column {
	return module.Column{Header: header, Value: func(_ *model.Cluster, node string) string { return prefix + node }}
}

// owner is a module whose status is the given one.
type owner module.Status

func (o owner) Status() module.Status {
	return module.Status(o)
}

// differ is a module with a line for virga status, and a status with a line of its own.
type differ struct {
	testModule

	label string
}

func (d differ) Status() module.Status {
	return module.Status{Lines: func(*model.Cluster, []module.Module) []module.Line {
		return []module.Line{{Label: "own", Text: d.label}}
	}}
}

func (d differ) Differences(c *model.Cluster) []module.Line {
	return []module.Line{{Label: d.label, Text: strconv.Itoa(len(c.Nodes))}}
}

func TestDifferencesKeepTheOrderOfTheModules(t *testing.T) {
	loaded := []module.Module{differ{label: "b"}, testModule{name: "plain"}, differ{label: "a"}}

	got := module.DifferencesOf(loaded, twoNodes())
	want := []module.Line{{Label: "b", Text: "2"}, {Label: "a", Text: "2"}}
	if !slices.Equal(got, want) {
		t.Errorf("DifferencesOf = %v, want %v", got, want)
	}
}

func TestReportHasTheDifferencesAfterTheLines(t *testing.T) {
	for _, tc := range []struct {
		name string
		m    module.StatusOwner
		want []module.Line
	}{
		{"with lines", differ{label: "a"}, []module.Line{{Label: "own", Text: "a"}, {Label: "a", Text: "2"}}},
		{"without lines", quiet{differ{label: "a"}}, []module.Line{{Label: "a", Text: "2"}}},
	} {
		got := module.ReportOf(tc.m, twoNodes(), nil).Lines
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: Lines = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// quiet is a differ whose status has no lines of its own.
type quiet struct{ differ }

func (quiet) Status() module.Status {
	return module.Status{}
}

func TestReportHasNodeFirst(t *testing.T) {
	report := module.ReportOf(owner(module.Status{Columns: []module.Column{column("A", "a "), column("B", "b ")}}), twoNodes(), nil)

	want := []string{"NODE", "A", "B"}
	if !slices.Equal(report.Header, want) {
		t.Errorf("Header = %q, want %q", report.Header, want)
	}

	rows := [][]string{{"node-1", "a node-1", "b node-1"}, {"node-2", "a node-2", "b node-2"}}
	if !slices.EqualFunc(report.Rows, rows, slices.Equal[[]string]) {
		t.Errorf("Rows = %q, want %q", report.Rows, rows)
	}
}

func TestReportWithoutColumnsHasNoTable(t *testing.T) {
	report := module.ReportOf(owner(module.Status{}), twoNodes(), nil)

	if report.Header != nil || report.Rows != nil {
		t.Errorf("Header = %q and Rows = %q, want nil", report.Header, report.Rows)
	}
}

func TestReportWithoutLines(t *testing.T) {
	report := module.ReportOf(owner(module.Status{}), twoNodes(), nil)

	if report.Lines != nil {
		t.Errorf("Lines = %v, want nil", report.Lines)
	}
}

func TestLinesGetTheLoadedModules(t *testing.T) {
	var got []string

	status := module.Status{Lines: func(_ *model.Cluster, loaded []module.Module) []module.Line {
		for _, m := range loaded {
			got = append(got, m.Name())
		}

		return nil
	}}

	module.ReportOf(owner(status), twoNodes(), []module.Module{testModule{name: "b"}, testModule{name: "a"}})

	want := []string{"b", "a"}
	if !slices.Equal(got, want) {
		t.Errorf("Lines got the modules %q, want %q", got, want)
	}
}

func TestReportOfDoesNotCallObserve(t *testing.T) {
	status := module.Status{Observe: func(context.Context, *module.Target, *model.Cluster) error {
		t.Error("ReportOf called Observe")

		return nil
	}}

	module.ReportOf(owner(status), twoNodes(), nil)
}

func TestReportText(t *testing.T) {
	status := module.Status{Lines: func(*model.Cluster, []module.Module) []module.Line {
		return []module.Line{{Label: "central", Text: "a"}, {Label: "connection", Text: "x"}, {Label: "central", Text: "b"}}
	}}
	report := module.ReportOf(owner(status), twoNodes(), nil)

	got, want := report.Text("central"), []string{"a", "b"}
	if !slices.Equal(got, want) {
		t.Errorf("Text(central) = %q, want %q", got, want)
	}

	got = report.Text("none")
	if len(got) != 0 {
		t.Errorf("Text(none) = %q, want none", got)
	}
}
