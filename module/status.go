package module

import (
	"context"
	"maps"
	"slices"

	"hosaka.cc/virga/model"
)

// StatusOwner is a module that has a status of its own, which shows more about
// its part of the cluster than the table of virga status. The status is the
// command virga <module> status. It prints a table with a row for each node,
// and lines under the table. A module with a status can't give the name status
// to one of its operations, checks or local commands, because Virga then
// refuses to start.
//
// Assert in your package that your type is a StatusOwner:
//
//	var _ module.StatusOwner = Module{}
//
// Without that line, a method with a wrong signature still compiles, and Virga
// takes the module for one without a status.
type StatusOwner interface {
	// Status returns the status of the module.
	Status() Status
}

// Status is what the status of a module shows and reads. [ReportOf] turns the
// status of a module into the text of one model.
//
// The columns here are independent of those of [StatusColumns], which are for
// virga status. A module can have either of them or both.
type Status struct {
	// Description is the text that the help of the command starts with. A
	// status with an Observe says here which requests that read sends and
	// to whom, because the help of the other commands that read the cluster
	// promises requests to the cluster alone.
	Description string

	// Columns are the columns of the table after NODE, which Virga adds as
	// the first column. The rows are the nodes of the model, sorted by
	// name. A status without columns has no table. The Value of a column
	// gets the model alone.
	Columns []Column

	// Lines returns the lines under the table, in the order that the status
	// shows them. If Lines is nil, the status has no lines.
	//
	// c is the model. loaded are the modules that Virga loaded, in the
	// order in which it observes them, as the plan of an operation gets
	// them. So a line can say what another module does, for example which
	// module upgrades a controller.
	Lines func(c *model.Cluster, loaded []Module) []Line

	// Observe reads what the status needs beyond the observation, and puts
	// it into the model. It changes nothing on the cluster. Virga calls it
	// once, on the model that it observed, before it asks the columns and
	// the lines. If Observe is nil, the status reads nothing more.
	//
	// Observe is often the read of the module itself. It can also be the
	// read of another module, when the status shows what that module reads.
	//
	// t is the target to reach the cluster through. When a read fails, put
	// the reason into the model and let a line show it. Return an error
	// only when the status can't go on at all.
	Observe func(ctx context.Context, t *Target, c *model.Cluster) error
}

// Differ is a module that compares its part of the topology with the cluster
// and finds differences that fail nothing, such as one that matters only for a
// new node. virga status shows the lines of every loaded module under its
// checks. If the module is also a [StatusOwner], virga <module> status shows
// its lines too, after the lines of its [Status].
//
// Assert in your package that your type is a Differ:
//
//	var _ module.Differ = Module{}
//
// Without that line, a method with a wrong signature still compiles, and Virga
// shows no lines of the module.
type Differ interface {
	// Differences returns one line for each difference that the model c
	// has, and nil without one. Give no line about a value that wasn't
	// read. c can have no topology, and then there is nothing to compare.
	//
	// The label of Virga's own modules is "differs".
	Differences(c *model.Cluster) []Line
}

// DifferencesOf returns the lines of every module of loaded that is a
// [Differ], in the order of loaded.
func DifferencesOf(loaded []Module, c *model.Cluster) []Line {
	var lines []Line

	for _, m := range loaded {
		d, ok := m.(Differ)
		if ok {
			lines = append(lines, d.Differences(c)...)
		}
	}

	return lines
}

// Line is one line under a status.
type Line struct {
	// Label says what the line is about, such as "next update". More than
	// one line can have the same label.
	Label string `json:"label"`

	// Text is what the status says after the label. It is one line of text,
	// and Virga doesn't wrap it.
	Text string `json:"text"`
}

// Report is what a status says of one model.
type Report struct {
	// Header has the headings of the table, of which NODE is the first. It
	// is nil when the status has no table.
	Header []string

	// Rows has one row for each node, sorted by the name of the node. Each
	// row has a cell for each heading in Header. It is nil when the status
	// has no table.
	Rows [][]string

	// Lines are the lines under the table, in the order that the status
	// shows them.
	Lines []Line
}

// ReportOf returns what the status of m says of the model c. loaded are the
// modules that Virga loaded, in the order in which it observes them, and the
// Lines of the status gets them. If m is a [Differ], its differences are the
// last lines of the report.
//
// ReportOf doesn't call the Observe of the status, so it reads nothing from a
// cluster. To have what that Observe reads, call it on c first.
func ReportOf(m StatusOwner, c *model.Cluster, loaded []Module) Report {
	var r Report

	s := m.Status()

	if len(s.Columns) > 0 {
		r.Header = []string{"NODE"}
		for _, column := range s.Columns {
			r.Header = append(r.Header, column.Header)
		}

		for _, node := range slices.Sorted(maps.Keys(c.Nodes)) {
			row := []string{node}
			for _, column := range s.Columns {
				row = append(row, column.Value(c, node))
			}

			r.Rows = append(r.Rows, row)
		}
	}

	if s.Lines != nil {
		r.Lines = s.Lines(c, loaded)
	}

	d, ok := m.(Differ)
	if ok {
		r.Lines = append(r.Lines, d.Differences(c)...)
	}

	return r
}

// Text returns the texts of the lines that have label, in the order of the
// lines. It returns nil when no line has that label.
func (r Report) Text(label string) []string {
	var texts []string

	for _, line := range r.Lines {
		if line.Label == label {
			texts = append(texts, line.Text)
		}
	}

	return texts
}
