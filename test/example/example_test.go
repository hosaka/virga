//go:build example

// Package example runs the repositories under examples/ through the launcher, and needs what the system tests need, and tofu.
package example

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/adapter"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/stagedcopy"
	"hosaka.cc/virga/seam"
	"hosaka.cc/virga/test/pick"
	"hosaka.cc/virga/test/suite"
)

// ignoredName is the secrets file, which every example's .gitignore ignores and its manifest writes with writtenToken. listedName is a file git lists.
const (
	ignoredName  = "secrets.auto.tfvars"
	writtenToken = "made-up-for-the-test"
	listedName   = "listed-by-git.txt"
)

// exampleBound is how long one example may take, more than the 120 minutes virga test gives a scenario.
const exampleBound = 150 * time.Minute

// shape is what the steps expect of one example.
type shape struct {
	layers     []string // the lowest first
	fromCopy   []string // those built from the staged copy
	tests      []string // the names of its scenarios
	applied    string   // in tofu's state as the last layer's manifest keeps it
	module     string   // a file of the example's own module, "" for none
	hashed     string   // what an edit of it changes in the layers of fromCopy
	model      string   // the file its cluster's model is recorded in, "" for none
	unreadSize bool     // a power-off is refused for the size of its app's volume, which the last scenario leaves with an exact size
	updates    bool     // a scenario updates the cluster from the release UPDATE_FROM names to the one VIRGA_RELEASE names
}

// shapes are the examples by name.
var shapes = map[string]shape{
	"cluster-basic": {
		layers:   []string{"empty", "installed", "clustered", "platform"},
		fromCopy: []string{"platform"},
		tests:    []string{"TestPlacementMovesTheApp"},
		applied:  writtenToken,
	},
	"cluster-linstor": {
		layers:     []string{"empty", "installed", "clustered", "platform"},
		fromCopy:   []string{"clustered", "platform"},
		tests:      []string{"TestUpdateMovesLINSTOR", "TestPowerOffKeepsAGrownVolume", "TestAppRunsOnLINSTOR"},
		applied:    "storage.linstor.controller_connection",
		module:     "virga/controller/module.go",
		hashed:     "package cluster-linstor/virga/controller changed",
		model:      "linstor.json",
		unreadSize: true,
		updates:    true,
	},
	"cluster-ovn": {
		layers:   []string{"empty", "installed", "clustered", "platform"},
		fromCopy: []string{"platform"},
		tests:    []string{"TestAppsReachEachOtherOverOVN"},
		applied:  "network.ovn.northbound_connection",
		module:   "virga/centrals/module.go",
		hashed:   "package cluster-ovn/virga/centrals changed",
		model:    "ovn.json",
	},
}

// packed is the start of whatever is gzip then base64, and the rest of it.
var packed = regexp.MustCompile(`H4sI[A-Za-z0-9+/]+=*`)

// exampleTest is what the steps of one example share, each working on what the ones before it left.
type exampleTest struct {
	shape

	ctx      context.Context // done once the driver is interrupted or the example is over exampleBound
	name     string          // the example's, its topology's and its environment's
	checkout string          // the Virga that the copy's virga/ is built with
	launcher string          // the path of the built cmd/virga
	repo     string          // the copy
	state    string          // $XDG_STATE_HOME of every command
	builds   string          // where the launcher builds the copy's virga/, "" until copy

	ignored, listed trace             // of the file git ignores and of the one it lists
	copied          map[string]string // what the copy holds at the end of the step copy, from marker on with that step's two files
	printed         bytes.Buffer      // by every virga command
}

// trace is what would show that a file was read. Its name isn't in it, since a staged copy has a secrets file of its own.
type trace struct {
	marker string // never printed
	sum    string // the content's SHA-256
	inKey  string // the hash a layer's key would have
}

// place is something a run leaves behind, a file, a key of the environment's project or the launcher's output.
type place struct {
	name    string
	content []byte
}

func TestExample(t *testing.T) {
	// The scenario's environment is the topology's, and its layers are the copy's.
	t.Setenv("VIRGA_ENV", "")
	t.Setenv("VIRGA_REUSE_STALE", "")

	checkout, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}

	ctx, stop := interruptible(t.Context())
	defer stop()

	for _, name := range chosen(t, checkout) {
		expected, ok := shapes[name]
		if !ok {
			t.Fatalf("shapes doesn't say what to expect of the example %s", name)
		}

		state := filepath.Join(os.TempDir(), "virga-example", name, "state")
		e := &exampleTest{shape: expected, name: name, checkout: checkout, state: state}

		var cancel context.CancelFunc

		e.ctx, cancel = context.WithTimeout(ctx, exampleBound)
		passed := t.Run(name, e.run)

		cancel()

		// A failed example leaves its machines running, so the next one isn't started beside them.
		if !passed {
			t.FailNow()
		}
	}
}

// chosen are the examples VIRGA_EXAMPLE takes, one by its name or all of them.
func chosen(t *testing.T, checkout string) []string {
	t.Helper()

	adapters, err := filepath.Glob(filepath.Join(checkout, "examples", "*", "virga"))
	if err != nil || len(adapters) == 0 {
		t.Fatalf("there is no example under %s: %v", checkout, err)
	}

	var names []string
	for _, dir := range adapters {
		names = append(names, filepath.Base(filepath.Dir(dir)))
	}

	want := os.Getenv("VIRGA_EXAMPLE")

	switch {
	case want == "all":
		return names
	case slices.Contains(names, want):
		return []string{want}
	default:
		t.Fatalf("VIRGA_EXAMPLE=%q, want all or one of %s", want, strings.Join(names, ", "))

		return nil
	}
}

func (e *exampleTest) run(t *testing.T) {
	_, taken := e.project(t)
	if taken {
		t.Fatalf("the environment %s exists, and this test makes and deletes its own. virga env delete %s makes way for it", e.name, e.name)
	}

	// An environment's lock and records are in the state directory, so it's emptied only without one.
	err := os.RemoveAll(e.state)
	if err != nil {
		t.Fatalf("emptying the state directory: %v", err)
	}

	t.Setenv("XDG_STATE_HOME", e.state)

	tmp := t.TempDir()
	e.launcher, e.repo = filepath.Join(tmp, "bin", "virga"), filepath.Join(tmp, e.name)

	t.Cleanup(func() {
		if e.builds == "" {
			return
		}

		err := os.RemoveAll(e.builds)
		if err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})

	steps := []struct {
		name string
		run  func(t *testing.T)
	}{
		{"copy", e.copy},
		{"no checkout", e.noCheckout},
		{"marker", e.marker},
		{"scenario", e.scenario},
		{"record", e.record},
		{"unread size", e.refusedUnread},
		{"nowhere", e.nowhere},
		{"stale", e.stale},
		{"delete", e.delete},
	}

	for _, s := range steps {
		if !t.Run(s.name, s.run) {
			t.Fatalf("%s failed. The environment is left as it is, if there is one: virga env shell %s looks into it, and virga env delete %s makes way for the next run", s.name, e.name, e.name)
		}
	}
}

// copy builds the launcher and copies the example out of the checkout, with its virga/ on that checkout.
func (e *exampleTest) copy(t *testing.T) {
	e.command(t, e.checkout, "go", "build", "-o", e.launcher, "./cmd/virga")

	example := filepath.Join(e.checkout, "examples", e.name)

	listed, err := stagedcopy.List(e.ctx, example)
	e.uninterrupted(t)

	if err != nil {
		t.Fatal(err)
	}

	// Without a file to write or to edit, staging is a copy of what git lists.
	_, err = stagedcopy.Stage(seam.Manifest{}, example, e.repo, listed, seam.Facts{}, nil)
	if err != nil {
		t.Fatalf("copying %s: %v", example, err)
	}

	dir := filepath.Join(e.repo, "virga")
	e.command(t, dir, "go", "mod", "edit", "-replace", adapter.Own+"="+e.checkout)

	// In a cache that goes with the test an interrupted build leaves nothing. The launcher's is at the same path of the user's.
	cache := t.TempDir()

	binary, err := adapter.Build(e.ctx, dir, cache, t.Output())
	e.uninterrupted(t)

	if err != nil {
		t.Fatalf("building the copy's virga/: %v", err)
	}

	builds, err := filepath.Rel(cache, filepath.Dir(binary))
	if err != nil {
		t.Fatal(err)
	}

	e.builds = filepath.Join(adapter.CacheDir(), builds)
	e.copied = e.held(t)
}

// noCheckout has the launcher refuse the copy while git knows nothing of it.
func (e *exampleTest) noCheckout(t *testing.T) {
	s, err := env.SettingsFromEnv()
	if err != nil {
		t.Fatal(err)
	}

	args := []string{"env", "create", "--layer", e.last(), "--secureboot=" + strconv.FormatBool(s.SecureBoot)}
	if s.Pool != "" {
		args = append(args, "--pool", s.Pool)
	}

	release := os.Getenv("VIRGA_RELEASE")
	if release != "" {
		args = append(args, "--release", release)
	}

	code, _, stderr := e.virga(t, args...)
	if code != 2 || !strings.Contains(stderr, "isn't in a git checkout") || !strings.Contains(stderr, "git init") {
		t.Fatalf("env create outside a checkout = %d, %q, want 2 naming git init", code, stderr)
	}

	_, made := e.project(t)
	if made {
		t.Fatalf("a refused env create left the project %s", env.ProjectName(e.name))
	}
}

// marker makes the copy a git checkout and puts two files in it, a real secrets file, which git ignores and no one can open, and one it lists, each with a marker.
func (e *exampleTest) marker(t *testing.T) {
	e.command(t, e.repo, "git", "init", "--quiet")

	e.ignored = e.write(t, ignoredName, "app_token = %q\n")
	e.listed = e.write(t, listedName, "%s\n")

	e.command(t, e.repo, "git", "check-ignore", "--quiet", ignoredName)

	// Every command that opens it fails.
	err := os.Chmod(filepath.Join(e.repo, ignoredName), 0)
	if err != nil {
		t.Fatal(err)
	}

	e.copied = withOwn(e.copied, e.held(t), ignoredName, listedName)
}

// held is what the copy holds.
func (e *exampleTest) held(t *testing.T) map[string]string {
	t.Helper()

	held, err := files(e.repo)
	if err != nil {
		t.Fatalf("reading the copy: %v", err)
	}

	return held
}

// scenario runs the example's scenarios, and leaves the layers of the release under test alone when one of them updates to it.
func (e *exampleTest) scenario(t *testing.T) {
	if e.updates {
		older, newer := e.pair(t)
		t.Setenv("UPDATE_FROM", older)
		t.Setenv("VIRGA_RELEASE", newer)
	}

	code, stdout, _ := e.virga(t, "test")
	missing := slices.ContainsFunc(e.tests, func(test string) bool { return !strings.Contains(stdout, passed(test)) })

	if code != 0 || missing {
		t.Fatalf("virga test = %d, want 0 with each of %q passed", code, e.tests)
	}

	if e.updates {
		e.done(t, "env", "snapshot", "prune", e.name)
	}
}

// pair is the stable release before the one under test and the one under test.
func (e *exampleTest) pair(t *testing.T) (older, newer string) {
	t.Helper()

	run, err := pick.For(e.ctx, suite.Store(), os.Getenv("VIRGA_RELEASE"))
	e.uninterrupted(t)

	if err == nil {
		older, newer, err = run.Pair()
	}

	if err != nil {
		t.Fatal(err)
	}

	return older, newer
}

// record writes the model of the example's cluster into $VIRGA_RECORD, or into the test's own directory when VIRGA_RECORD is unset.
func (e *exampleTest) record(t *testing.T) {
	if e.model == "" {
		return
	}

	path := filepath.Join(cmp.Or(os.Getenv("VIRGA_RECORD"), t.TempDir()), e.model)

	code, _, stderr := e.virga(t, "model", "record", "--env", e.name, path)
	if code != 0 {
		t.Fatalf("model record = %d, %q, want 0", code, stderr)
	}

	data, err := os.ReadFile(path)
	if err != nil || bytes.Contains(data, []byte("PRIVATE KEY")) || bytes.Contains(data, []byte(writtenToken)) {
		t.Fatalf("the recorded model %s holds a secret or can't be read: %v", path, err)
	}
}

// nowhere finds no file of Virga's in the copy, and the ignored file in nothing the scenario left, once the same search has found the listed one.
func (e *exampleTest) nowhere(t *testing.T) {
	written := changes(e.copied, e.held(t))
	if len(written) > 0 {
		t.Errorf("the copy isn't as the steps copy and marker left it: %q", written)
	}

	left := e.left(t)
	staged := "/workspace/copy/"

	at := slices.IndexFunc(left, func(p place) bool { return strings.HasSuffix(p.name, staged+listedName) && p.has(e.listed.marker) })
	if at < 0 {
		t.Fatal("the search doesn't find the listed file's marker in a staged copy, so what it doesn't find proves nothing")
	}

	run := strings.TrimSuffix(left[at].name, staged+listedName)
	manifest := "user.virga.manifest." + e.last() + ".*"

	for _, known := range []struct{ what, text, in string }{
		{"the written token", writtenToken, run + staged + ignoredName},
		{"the written token", writtenToken, "user.virga.kept.tofu"},
		{"tofu's state", e.applied, manifest},
		{"the listed file's hash", e.listed.inKey, manifest},
		{"the listed file's name", listedName, manifest},
		{"tofu's record of its backend", `"backend"`, run + "/workspace/scratch/data/*"},
		{"tofu's summary", "Apply complete!", run + "/log"},
		{"a scenario's result", passed(e.tests[0]), "virga's output"},
	} {
		if !slices.ContainsFunc(left, func(p place) bool { return p.named(known.in) && p.has(known.text) }) {
			t.Errorf("the search doesn't find %s in %s, so what it doesn't find proves nothing", known.what, known.in)
		}
	}

	for _, p := range left {
		for _, secret := range []struct{ what, text string }{
			{"marker", e.ignored.marker},
			{"SHA-256", e.ignored.sum},
			{"hash in a key", e.ignored.inKey},
		} {
			if p.has(secret.text) {
				t.Errorf("the ignored file's %s is in %s", secret.what, p.name)
			}
		}
	}

	t.Logf("searched %d files, keys and outputs", len(left))
}

// stale edits a file of the root and one of the example's own module, which the layers of fromCopy are built from, then a scenario, which nothing is.
func (e *exampleTest) stale(t *testing.T) {
	e.changed(t)

	suite.AppendLine(t, filepath.Join(e.repo, "main.tf"), "# an edit")

	want := []string{"file main.tf changed"}
	e.changed(t, want...)

	if e.module != "" {
		suite.AppendLine(t, filepath.Join(e.repo, e.module), "// an edit")

		want = append(want, e.hashed)
		e.changed(t, want...)
	}

	suite.AppendLine(t, filepath.Join(e.repo, "virga", "cluster_test.go"), "// an edit")
	e.changed(t, want...)
}

// changed holds the environment to the layers of fromCopy being stale for the reasons in want, or current without any, and every other being current.
func (e *exampleTest) changed(t *testing.T, want ...string) {
	t.Helper()

	states := e.states(t)

	for _, s := range states {
		var reasons []string
		if slices.Contains(e.fromCopy, s.Layer) {
			reasons = want
		}

		if s.Current != (len(reasons) == 0) || !slices.Equal(slices.Sorted(slices.Values(s.Changed)), slices.Sorted(slices.Values(reasons))) {
			t.Fatalf("the layers are %+v, want %q changed by %q and every other current", states, e.fromCopy, want)
		}
	}
}

func (e *exampleTest) delete(t *testing.T) {
	code, _, stderr := e.virga(t, "env", "delete", e.name)
	if code != 0 {
		t.Fatalf("env delete = %d, %q, want 0", code, stderr)
	}

	_, left := e.project(t)
	if left {
		t.Fatalf("env delete left the project %s", env.ProjectName(e.name))
	}
}

// virga runs the launcher in the copy, its output going to the test's as it comes, and returns the exit code, stdout and stderr.
func (e *exampleTest) virga(t *testing.T, args ...string) (int, string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	cmd := exec.CommandContext(e.ctx, e.launcher, args...)
	cmd.Dir = e.repo
	cmd.Stdout, cmd.Stderr = io.MultiWriter(&stdout, t.Output()), io.MultiWriter(&stderr, t.Output())
	endable(cmd)

	started := time.Now()
	err := cmd.Run()
	e.uninterrupted(t)

	_, exited := errors.AsType[*exec.ExitError](err)
	if err != nil && !exited {
		t.Fatalf("virga %s: %v", strings.Join(args, " "), err)
	}

	t.Logf("virga %s took %s", strings.Join(args, " "), time.Since(started).Round(time.Second))
	e.printed.Write(stdout.Bytes())
	e.printed.Write(stderr.Bytes())

	return cmd.ProcessState.ExitCode(), stdout.String(), stderr.String()
}

// project is the config of the environment's project, and false when there is none.
func (e *exampleTest) project(t *testing.T) (map[string]string, bool) {
	t.Helper()

	var projects []api.Project

	err := json.Unmarshal(e.command(t, "", "incus", "project", "list", "virga:", "--format", "json"), &projects)
	if err != nil {
		t.Fatalf("incus project list virga:: %v", err)
	}

	for _, p := range projects {
		if p.Name == env.ProjectName(e.name) {
			return p.Config, true
		}
	}

	return nil, false
}

// passed is what go test prints of the scenario test when it passes.
func passed(test string) string { return "--- PASS: " + test + " (" }

// last is the example's last layer.
func (e *exampleTest) last() string { return e.layers[len(e.layers)-1] }

// states are the environment's layers as the launcher lists them, which have to be the example's.
func (e *exampleTest) states(t *testing.T) []engine.LayerState {
	t.Helper()

	code, stdout, stderr := e.virga(t, "env", "snapshot", "list", e.name, "--format", "json")
	if code != 0 {
		t.Fatalf("env snapshot list = %d, %q, want 0", code, stderr)
	}

	states := suite.LayerStates(t, stdout)
	if !slices.EqualFunc(states, e.layers, func(s engine.LayerState, name string) bool { return s.Layer == name }) {
		t.Fatalf("the layers are %+v, want %q", states, e.layers)
	}

	return states
}

// write makes a file with a fresh marker in the copy.
func (e *exampleTest) write(t *testing.T, name, format string) trace {
	t.Helper()

	random := make([]byte, 16)
	_, _ = rand.Read(random)
	marker := hex.EncodeToString(random)
	content := []byte(fmt.Sprintf(format, marker))

	err := os.WriteFile(filepath.Join(e.repo, name), content, 0o600)
	if err != nil {
		t.Fatal(err)
	}

	inKey, err := stagedcopy.Sum(e.repo, stagedcopy.Entry{Path: name, Mode: 0o644})
	if err != nil {
		t.Fatal(err)
	}

	sum := sha256.Sum256(content)

	return trace{marker: marker, sum: hex.EncodeToString(sum[:]), inKey: inKey}
}

// left is every file under the state directory, every key of the environment's project that is Virga's and what the launcher printed.
func (e *exampleTest) left(t *testing.T) []place {
	t.Helper()

	places := []place{{name: "virga's output", content: e.printed.Bytes()}}

	err := filepath.WalkDir(e.state, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}

		content, err := os.ReadFile(path)
		places = append(places, place{name: path, content: unpacked(content)})

		return err
	})
	if err != nil {
		t.Fatalf("reading what the runs left: %v", err)
	}

	config, _ := e.project(t)
	for key, value := range config {
		if !strings.HasPrefix(key, "user.virga.") {
			continue
		}

		if strings.HasPrefix(key, "user.virga.kept.") || strings.HasPrefix(key, "user.virga.manifest.") {
			t.Logf("%s takes %d bytes", key, len(value))
		}

		places = append(places, place{name: key, content: unpacked([]byte(value))})
	}

	return places
}

// named reports whether the place's whole name matches pattern, where a * stands for anything but a slash.
func (p place) named(pattern string) bool {
	matched, err := filepath.Match(pattern, p.name)

	return err == nil && matched
}

// has reports text in the place's content or in its name, as a file's path.
func (p place) has(text string) bool {
	return strings.Contains(p.name, text) || bytes.Contains(p.content, []byte(text))
}

// unpacked is content with everything in it that is gzip then base64, tofu's state for one, unpacked behind it.
func unpacked(content []byte) []byte {
	out := slices.Clone(content)

	for _, text := range packed.FindAll(content, -1) {
		r, err := gzip.NewReader(base64.NewDecoder(base64.StdEncoding, bytes.NewReader(text)))
		if err != nil {
			continue
		}

		// One that is cut short is searched as far as it goes.
		plain, _ := io.ReadAll(r)
		out = append(out, plain...)
	}

	return out
}

// uninterrupted fails the step once the driver is interrupted or the example is over exampleBound.
func (e *exampleTest) uninterrupted(t *testing.T) {
	t.Helper()

	switch {
	case errors.Is(e.ctx.Err(), context.DeadlineExceeded):
		t.Fatalf("%s took over %.0f minutes", e.name, exampleBound.Minutes())
	case e.ctx.Err() != nil:
		t.Fatal("interrupted")
	}
}

// command runs a command in dir, "" for the test's own directory, and is what it prints on stdout.
func (e *exampleTest) command(t *testing.T, dir, name string, args ...string) []byte {
	t.Helper()

	var stderr bytes.Buffer

	cmd := exec.CommandContext(e.ctx, name, args...)
	cmd.Dir, cmd.Stderr = dir, &stderr
	endable(cmd)

	out, err := cmd.Output()
	e.uninterrupted(t)

	if err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, &stderr)
	}

	return out
}
