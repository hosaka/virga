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

// packageLogs are the files in dir that hold each package's lines.
type packageLogs struct {
	dir   string
	files map[string]*os.File
	err   error
}

// add writes line to the package's file, nothing more after an error.
func (p *packageLogs) add(name, line string) {
	if p.err != nil {
		return
	}

	file, ok := p.files[name]
	if !ok {
		file, p.err = createFile(filepath.Join(p.dir, strings.ReplaceAll(name, "/", "-")+".log"))
		if p.err != nil {
			return
		}

		p.files[name] = file
	}

	_, p.err = fmt.Fprintln(file, line)
}

// close closes the files and returns the first error of them all.
func (p *packageLogs) close() error {
	for _, file := range p.files {
		p.err = cmp.Or(p.err, file.Close())
	}

	return p.err
}

// logEvents prints the lines of the events in r to w, each behind its package, copies r to raw and gives each package's lines to keep. A failed copy is returned at the end.
func logEvents(r io.Reader, raw, w io.Writer, keep func(name, line string)) error {
	var rawErr error

	// partial is what each package printed of a line it hasn't ended.
	partial := map[string]string{}

	say := func(name, line string) {
		_, _ = fmt.Fprintf(w, "[%s] %s\n", name, line)

		keep(name, line)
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

// keepEvents is logEvents with the events kept in file, each package's lines in the directory named like it without .json, and the tests that didn't pass named at the end. It prints the log even when it can't keep them.
func keepEvents(file string, r io.Reader, w io.Writer) error {
	raw, err := createFile(file)
	if err != nil {
		return errors.Join(err, logEvents(r, io.Discard, w, func(string, string) {}))
	}

	logs := packageLogs{dir: strings.TrimSuffix(file, ".json"), files: map[string]*os.File{}}

	err = errors.Join(logEvents(r, raw, w, logs.add), raw.Close())
	logsErr := logs.close()

	if err != nil {
		return errors.Join(err, logsErr)
	}

	run, err := readRunIn(file)
	_, printErr := fmt.Fprintf(w, "%sevents: %s\n", run.notPassed(), file)

	return errors.Join(err, printErr, logsErr)
}

// createFile creates file and the directory it is in.
func createFile(file string) (*os.File, error) {
	err := os.MkdirAll(filepath.Dir(file), 0o755)
	if err != nil {
		return nil, err
	}

	return os.Create(file)
}
