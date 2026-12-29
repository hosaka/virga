package cli_test

import (
	"reflect"
	"testing"
	"time"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/env"
)

func TestEnvColumns(t *testing.T) {
	created := time.Date(2026, 12, 20, 10, 15, 30, 0, time.UTC)

	header, rows := cli.EnvTable([]env.Summary{
		{Name: "lab", Release: "202612240411", Subnet: "10.171.0.0/24", Nodes: 3, Machines: 3, Running: 3, Created: &created, From: "/srv/lab"},
		{Name: "lost", Nodes: 3, Machines: 3, Running: 2},
		{Name: "off", Nodes: 3, Machines: 3},
		{Name: "unmade", Nodes: 3},
	})

	columns := []string{"NAME", "STATE", "RELEASE", "NODES", "SUBNET", "CREATED", "FROM", "LOCK"}
	if !reflect.DeepEqual(header, columns) {
		t.Errorf("the header is %q, want %q", header, columns)
	}

	want := [][]string{
		{"lab", "running", "202612240411", "3", "10.171.0.0/24", "2026-12-20T10:15:30Z", "/srv/lab", "-"},
		{"lost", "2 of 3 running", "", "3", "", "-", "-", "-"},
		{"off", "stopped", "", "3", "", "-", "-", "-"},
		{"unmade", "no machines", "", "3", "", "-", "-", "-"},
	}

	if !reflect.DeepEqual(rows, want) {
		t.Errorf("the rows are %q, want %q", rows, want)
	}
}
