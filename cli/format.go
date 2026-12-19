package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	incuscli "github.com/lxc/incus/v7/shared/cmd"
)

// The formats --format takes.
const (
	formatCSV     = incuscli.TableFormatCSV
	formatJSON    = incuscli.TableFormatJSON
	formatTable   = incuscli.TableFormatTable
	formatYAML    = incuscli.TableFormatYAML
	formatCompact = incuscli.TableFormatCompact
)

var formats = []string{formatCSV, formatJSON, formatTable, formatYAML, formatCompact}

// format is the value of --format, one of formats.
type format string

// String is the format's name.
func (f *format) String() string {
	return string(*f)
}

// Set takes one of formats.
func (f *format) Set(value string) error {
	if !slices.Contains(formats, value) {
		return fmt.Errorf("the format is one of %s", strings.Join(formats, ", "))
	}

	*f = format(value)

	return nil
}

// Type is string, as in the Incus CLI's --format.
func (*format) Type() string {
	return "string"
}

// render prints rows under header in csv, table and compact, or else doc. YAML is made from doc's JSON, so both have the same keys.
func render(w io.Writer, f format, header []string, rows [][]string, doc any) error {
	if f == formatYAML {
		data, err := json.Marshal(doc)
		if err != nil {
			return err
		}

		var plain any

		err = json.Unmarshal(data, &plain)
		if err != nil {
			return err
		}

		doc = plain
	}

	return incuscli.RenderTable(w, string(f), header, rows, doc)
}

// column is a column of a list: its letter for -c, its header and its value in a record.
type column[T any] struct {
	letter rune
	header string
	value  func(T) string
}

// columns is the value of -c, the columns of a list its letters pick, in their order.
type columns[T any] struct {
	all    []column[T]
	picked []column[T]
}

// newColumns are a list's columns, every one picked until Set.
func newColumns[T any](all ...column[T]) *columns[T] {
	return &columns[T]{all: all, picked: all}
}

// String is the picked columns' letters.
func (c *columns[T]) String() string {
	var letters strings.Builder
	for _, col := range c.picked {
		letters.WriteRune(col.letter)
	}

	return letters.String()
}

// Set picks the columns its letters name.
func (c *columns[T]) Set(letters string) error {
	var picked []column[T]

	for _, letter := range letters {
		i := slices.IndexFunc(c.all, func(col column[T]) bool { return col.letter == letter })
		if i < 0 {
			return fmt.Errorf("%q isn't a column, the columns are %s", letter, newColumns(c.all...))
		}

		picked = append(picked, c.all[i])
	}

	if len(picked) == 0 {
		return fmt.Errorf("give at least one of the columns %s", newColumns(c.all...))
	}

	c.picked = picked

	return nil
}

// Type is string, as in the Incus CLI's -c.
func (*columns[T]) Type() string {
	return "string"
}

// table is the picked columns' header and a row of them per record.
func (c *columns[T]) table(records []T) ([]string, [][]string) {
	header := make([]string, 0, len(c.picked))
	for _, col := range c.picked {
		header = append(header, col.header)
	}

	rows := make([][]string, 0, len(records))

	for _, record := range records {
		row := make([]string, 0, len(c.picked))
		for _, col := range c.picked {
			row = append(row, col.value(record))
		}

		rows = append(rows, row)
	}

	return header, rows
}

// help lists every column by its letter, for a list's description.
func (c *columns[T]) help() string {
	var lines strings.Builder

	lines.WriteString("Columns, by letter for -c:\n")

	for _, col := range c.all {
		fmt.Fprintf(&lines, "  %c  %s\n", col.letter, col.header)
	}

	return lines.String()
}
