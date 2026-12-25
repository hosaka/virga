package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	hostPackage   = "hosaka.cc/virga/test/system/host"
	removePackage = "hosaka.cc/virga/test/system/cluster/remove"
	updatePackage = "hosaka.cc/virga/test/system/update"
)

// stream is events as go test -json prints them.
func stream(t *testing.T, events ...map[string]any) string {
	t.Helper()

	var b strings.Builder

	for _, e := range events {
		line, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}

		b.Write(line)
		b.WriteString("\n")
	}

	return b.String()
}

func output(pkg, text string) map[string]any {
	return map[string]any{"Action": "output", "Package": pkg, "Output": text}
}

// logged is what logEvents prints for input.
func logged(t *testing.T, input string) string {
	t.Helper()

	var raw, out bytes.Buffer

	err := logEvents(strings.NewReader(input), &raw, &out, func(string, string) {})
	if err != nil {
		t.Fatalf("logEvents: %v", err)
	}

	if raw.String() != input {
		t.Fatalf("the raw copy is %q, want the input %q", raw.String(), input)
	}

	return out.String()
}

func TestLogPutsThePackageBeforeEachLine(t *testing.T) {
	got := logged(t, stream(t,
		output(removePackage, "=== RUN   TestClusterRemoveByHand\n"),
		output(hostPackage, "=== RUN   TestHost\n"),
		output(removePackage, "--- PASS: TestClusterRemoveByHand (1.00s)\n"),
		output(hostPackage, "ok  \t"+hostPackage+"\t2.000s\n"),
		output("hosaka.cc/virga/test/pick", "PASS\n"),
	))

	want := "[cluster/remove] === RUN   TestClusterRemoveByHand\n" +
		"[host] === RUN   TestHost\n" +
		"[cluster/remove] --- PASS: TestClusterRemoveByHand (1.00s)\n" +
		"[host] ok  \t" + hostPackage + "\t2.000s\n" +
		"[hosaka.cc/virga/test/pick] PASS\n"
	if got != want {
		t.Fatalf("logEvents printed:\n%s\nwant:\n%s", got, want)
	}
}

func TestLogJoinsALineThatCameInPieces(t *testing.T) {
	got := logged(t, stream(t,
		output(hostPackage, "half"),
		output(updatePackage, "whole\n"),
		output(hostPackage, " line\n"),
	))

	if got != "[update] whole\n[host] half line\n" {
		t.Fatalf("logEvents printed %q", got)
	}

	for _, action := range []string{"pass", "fail", "skip"} {
		got := logged(t, stream(t,
			output(hostPackage, "left"),
			map[string]any{"Action": action, "Package": hostPackage},
			output(updatePackage, "after\n"),
		))

		if got != "[host] left\n[update] after\n" {
			t.Errorf("logEvents with a %s printed %q", action, got)
		}
	}

	got = logged(t, stream(t, output(updatePackage, "cut"), output(hostPackage, "off")))
	if got != "[host] off\n[update] cut\n" {
		t.Errorf("logEvents printed %q at the end", got)
	}
}

func TestLogPrintsABuildFailure(t *testing.T) {
	got := logged(t, stream(t, map[string]any{
		"ImportPath": hostPackage + " [" + hostPackage + ".test]",
		"Action":     "build-output",
		"Output":     "host_test.go:1:1: expected 'package'\n",
	}))

	if got != "[host] host_test.go:1:1: expected 'package'\n" {
		t.Fatalf("logEvents printed %q", got)
	}
}

func TestLogPrintsWhatIsNoEvent(t *testing.T) {
	got := logged(t, "go: downloading x\n"+stream(t, output(hostPackage, "PASS\n"))+"{broken")

	if got != "go: downloading x\n[host] PASS\n{broken\n" {
		t.Fatalf("logEvents printed %q", got)
	}
}

func TestLogTakesALongLine(t *testing.T) {
	long := strings.Repeat("x", 1<<20)

	got := logged(t, stream(t, output(hostPackage, long+"\n")))
	if got != "[host] "+long+"\n" {
		t.Fatalf("logEvents printed %d bytes, want the line of %d whole", len(got), len(long))
	}
}

type fullDisk struct{ writes int }

func (f *fullDisk) Write([]byte) (int, error) {
	f.writes++

	return 0, errors.New("no space left on device")
}

func TestLogGoesOnWhenItCantKeepTheEvents(t *testing.T) {
	var (
		raw fullDisk
		out bytes.Buffer
	)

	input := stream(t, output(hostPackage, "one\n"), output(hostPackage, "two\n"))

	err := logEvents(strings.NewReader(input), &raw, &out, func(string, string) {})
	if err == nil || !strings.Contains(err.Error(), "no space left on device") {
		t.Fatalf("logEvents = %v, want the write's error", err)
	}

	if out.String() != "[host] one\n[host] two\n" || raw.writes != 1 {
		t.Fatalf("logEvents printed %q and wrote %d times, want both lines and one write", out.String(), raw.writes)
	}
}

func TestKeepEventsMakesTheDirectory(t *testing.T) {
	file := filepath.Join(t.TempDir(), "not", "there", "events.json")
	input := stream(t, output(hostPackage, "one\n"))

	var out bytes.Buffer

	err := keepEvents(file, strings.NewReader(input), &out)
	if err != nil || out.String() != "[host] one\nevents: "+file+"\n" {
		t.Fatalf("keepEvents = %v and printed %q, want the line and then the file", err, out.String())
	}

	kept, err := os.ReadFile(file)
	if err != nil || string(kept) != input {
		t.Fatalf("the file holds %q, %v, want %q", kept, err, input)
	}
}

func TestKeepEventsKeepsEachPackagesLinesInAFile(t *testing.T) {
	dir := t.TempDir()
	input := stream(t,
		output(removePackage, "one\n"),
		output(hostPackage, "two\n"),
		output(removePackage, "last "),
		output(hostPackage, "four\n"),
		output(removePackage, "one\n"),
	)

	err := keepEvents(filepath.Join(dir, "events.json"), strings.NewReader(input), io.Discard)
	if err != nil {
		t.Fatalf("keepEvents: %v", err)
	}

	for name, want := range map[string]string{"cluster-remove.log": "one\nlast one\n", "host.log": "two\nfour\n"} {
		got, err := os.ReadFile(filepath.Join(dir, "events", name))
		if err != nil || string(got) != want {
			t.Errorf("%s holds %q, %v, want %q", name, got, err, want)
		}
	}
}

func TestKeepEventsPrintsTheLogWithoutThePackagesFiles(t *testing.T) {
	dir := t.TempDir()

	err := os.WriteFile(filepath.Join(dir, "events"), nil, 0o644)
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer

	file := filepath.Join(dir, "events.json")
	input := stream(t, output(hostPackage, "one\n"), output(hostPackage, "two\n"))

	err = keepEvents(file, strings.NewReader(input), &out)
	if err == nil || out.String() != "[host] one\n[host] two\nevents: "+file+"\n" {
		t.Fatalf("keepEvents = %v and printed %q, want an error, both lines and then the file", err, out.String())
	}

	kept, err := os.ReadFile(file)
	if err != nil || string(kept) != input {
		t.Fatalf("the file holds %q, %v, want %q", kept, err, input)
	}
}

func TestKeepEventsNamesWhatDidNotPass(t *testing.T) {
	file := filepath.Join(t.TempDir(), "events.json")

	test := func(action, pkg, name string) map[string]any {
		return map[string]any{"Action": action, "Package": pkg, "Test": name}
	}

	input := stream(t,
		test("run", removePackage, "TestClusterRemoveByHand"),
		test("run", hostPackage, "TestHostPool"),
		test("run", updatePackage, "TestUpdate"),
		test("fail", removePackage, "TestClusterRemoveByHand/started"),
		test("fail", removePackage, "TestClusterRemoveByHand"),
		test("pass", hostPackage, "TestHostPool"),
	)

	var out bytes.Buffer

	err := keepEvents(file, strings.NewReader(input), &out)

	want := "[cluster/remove] failed: TestClusterRemoveByHand\n" +
		"[update] unfinished: TestUpdate\n" +
		"events: " + file + "\n"
	if err != nil || out.String() != want {
		t.Fatalf("keepEvents = %v and printed:\n%s\nwant:\n%s", err, out.String(), want)
	}
}

func TestKeepEventsPrintsTheLogWithoutAFile(t *testing.T) {
	inTheWay := filepath.Join(t.TempDir(), "file")

	err := os.WriteFile(inTheWay, nil, 0o644)
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer

	err = keepEvents(filepath.Join(inTheWay, "events.json"), strings.NewReader(stream(t, output(hostPackage, "one\n"))), &out)
	if err == nil || out.String() != "[host] one\n" {
		t.Fatalf("keepEvents = %v and printed %q, want an error and the line alone", err, out.String())
	}
}
