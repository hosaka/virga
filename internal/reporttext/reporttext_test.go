package reporttext_test

import (
	"testing"

	"hosaka.cc/virga/internal/reporttext"
	"hosaka.cc/virga/module"
)

const table = `┌────────┬────────┐
│  NODE  │ KERNEL │
├────────┼────────┤
│ node-1 │ 7.2    │
└────────┴────────┘
`

// compact is the same table in the compact format.
const compact = " NODE │KERNEL\nnode-1│7.2   \n"

func TestDraw(t *testing.T) {
	nodes := module.Report{Header: []string{"NODE", "KERNEL"}, Rows: [][]string{{"node-1", "7.2"}}}
	lines := []module.Line{{Label: "controller", Text: "on node-1"}, {Label: "next update", Text: "brings nothing"}}

	const drawn = "controller   on node-1\nnext update  brings nothing\n"

	cases := []struct {
		name   string
		report module.Report
		format string
		want   string
	}{
		{name: "a table and lines", report: module.Report{Header: nodes.Header, Rows: nodes.Rows, Lines: lines}, format: "table", want: table + "\n" + drawn},
		{name: "a table alone", report: nodes, format: "table", want: table},
		{name: "a compact table and lines", report: module.Report{Header: nodes.Header, Rows: nodes.Rows, Lines: lines}, format: "compact", want: compact + "\n" + drawn},
		{name: "lines alone", report: module.Report{Lines: lines}, format: "table", want: drawn},
		{name: "nothing", report: module.Report{}, format: "table", want: ""},
	}

	for _, tc := range cases {
		got, err := reporttext.Draw(tc.report, tc.format)
		if got != tc.want || err != nil {
			t.Errorf("%s is drawn as\n%s\n%v, want\n%s", tc.name, got, err, tc.want)
		}
	}

	got, err := reporttext.Draw(nodes, "poster")
	if got != "" || err == nil {
		t.Errorf("a format that Incus doesn't have is drawn as %q, %v, want an error", got, err)
	}
}
