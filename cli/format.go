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
