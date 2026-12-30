package statustest_test

import (
	"testing"

	"hosaka.cc/virga/internal/statustest"
	"hosaka.cc/virga/module"
)

const table = `┌────────┬────────┐
│  NODE  │ KERNEL │
├────────┼────────┤
│ node-1 │ 7.2    │
└────────┴────────┘
`

func TestDraw(t *testing.T) {
	nodes := module.Report{Header: []string{"NODE", "KERNEL"}, Rows: [][]string{{"node-1", "7.2"}}}
	lines := []module.Line{{Label: "controller", Text: "on node-1"}, {Label: "next update", Text: "brings nothing"}}

	const drawn = "controller   on node-1\nnext update  brings nothing\n"

	cases := []struct {
		name   string
		report module.Report
		want   string
	}{
		{name: "a table and lines", report: module.Report{Header: nodes.Header, Rows: nodes.Rows, Lines: lines}, want: table + "\n" + drawn},
		{name: "a table alone", report: nodes, want: table},
		{name: "lines alone", report: module.Report{Lines: lines}, want: drawn},
		{name: "nothing", report: module.Report{}, want: ""},
	}

	for _, tc := range cases {
		got := statustest.Draw(tc.report)
		if got != tc.want {
			t.Errorf("%s is drawn as\n%s\nwant\n%s", tc.name, got, tc.want)
		}
	}
}
