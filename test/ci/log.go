package main

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// systemTests is what the packages of the system tests begin with, left out of their names.
const systemTests = "hosaka.cc/virga/test/system/"

// event is a line of go test -json. A build's has ImportPath where a test's has Package.
type event struct {
	Time       time.Time
	Action     string
	Package    string
	ImportPath string
	Test       string
	Output     string
	Elapsed    float64
}

// parseEvent is the event line holds, false when it holds none.
func parseEvent(line []byte) (event, bool) {
	var e event

	err := json.Unmarshal(line, &e)

	return e, err == nil && e.Action != ""
}

// name is the event's package, as the log and the summary call it.
func (e event) name() string {
	path, _, _ := strings.Cut(cmp.Or(e.Package, e.ImportPath), " ")

	return strings.TrimPrefix(path, systemTests)
}

// isResult tells whether the event is how a test or a package ended.
func (e event) isResult() bool {
	return e.Action == "pass" || e.Action == "fail" || e.Action == "skip"
}

// ends tells whether the event is the one a package ends with.
func (e event) ends() bool {
	return e.Test == "" && e.isResult()
}

// eachLine calls f for each line of r, however long, with its newline where it has one.
func eachLine(r io.Reader, f func([]byte)) error {
	reader := bufio.NewReader(r)

	for {
		line, err := reader.ReadBytes('\n')
		if len(line) != 0 {
			f(line)
		}

		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return err
		}
	}
}

// logEvents prints the lines of the events in r to w, each behind its package, and copies r to raw. A failed copy is returned at the end.
func logEvents(r io.Reader, raw, w io.Writer) error {
	var rawErr error

	// partial is what each package printed of a line it hasn't ended.
	partial := map[string]string{}

	say := func(name, line string) {
		_, _ = fmt.Fprintf(w, "[%s] %s\n", name, line)
	}

	flush := func(name string) {
		if partial[name] != "" {
			say(name, partial[name])
		}

		delete(partial, name)
	}

	err := eachLine(r, func(line []byte) {
		if rawErr == nil {
			_, rawErr = raw.Write(line)
		}

		e, ok := parseEvent(line)

		switch {
		case !ok:
			_, _ = fmt.Fprintf(w, "%s\n", bytes.TrimSuffix(line, []byte("\n")))
		case e.Action == "output" || e.Action == "build-output":
			lines := strings.Split(partial[e.name()]+e.Output, "\n")
			for _, l := range lines[:len(lines)-1] {
				say(e.name(), l)
			}

			partial[e.name()] = lines[len(lines)-1]
		case e.ends():
			flush(e.name())
		}
	})

	for _, name := range slices.Sorted(maps.Keys(partial)) {
		flush(name)
	}

	return errors.Join(err, rawErr)
}

// keepEvents is logEvents with the events kept in file, whose directory it makes, and the tests that didn't pass named at the end. It prints the log even when it can't keep them.
func keepEvents(file string, r io.Reader, w io.Writer) error {
	raw, err := createFile(file)
	if err != nil {
		return errors.Join(err, logEvents(r, io.Discard, w))
	}

	err = errors.Join(logEvents(r, raw, w), raw.Close())
	if err != nil {
		return err
	}

	run, err := readRunIn(file)
	_, printErr := fmt.Fprintf(w, "%sevents: %s\n", run.notPassed(), file)

	return errors.Join(err, printErr)
}

// createFile creates file and the directory it is in.
func createFile(file string) (*os.File, error) {
	err := os.MkdirAll(filepath.Dir(file), 0o755)
	if err != nil {
		return nil, err
	}

	return os.Create(file)
}
