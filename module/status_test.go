package module_test

import (
	"context"
	"slices"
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

func TestReportHasNodeFirst(t *testing.T) {
	report := module.ReportOf(module.Status{Columns: []module.Column{column("A", "a "), column("B", "b ")}}, twoNodes(), nil)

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
	report := module.ReportOf(module.Status{}, twoNodes(), nil)

	if report.Header != nil || report.Rows != nil {
		t.Errorf("Header = %q and Rows = %q, want nil", report.Header, report.Rows)
	}
}

func TestReportWithoutLines(t *testing.T) {
	report := module.ReportOf(module.Status{}, twoNodes(), nil)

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

	module.ReportOf(status, twoNodes(), []module.Module{testModule{name: "b"}, testModule{name: "a"}})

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

	module.ReportOf(status, twoNodes(), nil)
}

func TestReportText(t *testing.T) {
	status := module.Status{Lines: func(*model.Cluster, []module.Module) []module.Line {
		return []module.Line{{Label: "central", Text: "a"}, {Label: "connection", Text: "x"}, {Label: "central", Text: "b"}}
	}}
	report := module.ReportOf(status, twoNodes(), nil)

	got, want := report.Text("central"), []string{"a", "b"}
	if !slices.Equal(got, want) {
		t.Errorf("Text(central) = %q, want %q", got, want)
	}

	got = report.Text("none")
	if len(got) != 0 {
		t.Errorf("Text(none) = %q, want none", got)
	}
}
