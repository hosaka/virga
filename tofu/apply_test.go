package tofu_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/stagedcopy"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/seam"
	"hosaka.cc/virga/tofu"
)

// The state the fake writes, others that a test makes up, one that is cut off, the ends of the error of an apply that started from none and from one older than an apply that was cut short, and the refusal of a second provider.
const (
	written        = `{"serial": 1}`
	earlier        = `{"lineage": "earlier"}`
	later          = `{"lineage": "later"}`
	cut            = `{"serial": 2, "resou`
	noState        = "the apply started from no state. If this cluster holds the root's resources already, their state is lost, and restoring a layer brings back a cluster and a state that match"
	secondProvider = "the root needs the provider hashicorp/random, and the seam manifest doesn't name it, so nothing was applied. Name it in Providers once its settings come from an environment file"
	older          = "the apply started from the state kept before one that was cut short, so the cluster may hold resources that no state names. Restore a layer with virga env snapshot restore"
)

// bench is a checkout with its root in infra/, the fake tofu, and an action that records what an apply does with it.
type bench struct {
	t         *testing.T
	repo      string
	scratch   string   // the run's
	log       string   // the fake's
	settings  string   // the fake's
	providers []string // the manifest names
	conf      string   // the client configuration made for the step
	action    *plan.Action
	open      int // workspaces no one closed

	doc    json.RawMessage // what the module keeps now
	kept   []keeping
	said   []string
	mu     sync.Mutex
	logged []string
	onLog  func(line string) // nil for nothing
}

// keeping is a document the module kept and how many times the fake had run by then.
type keeping struct {
	doc   tofu.Kept
	calls int
}

// newBench is a bench whose module keeps nothing, with the user's cache and git configuration out of the way.
func newBench(t *testing.T) *bench {
	t.Helper()

	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)

	b := &bench{t: t, repo: t.TempDir(), scratch: t.TempDir(), log: filepath.Join(t.TempDir(), "log"), providers: []string{"lxc/incus"}, conf: "/conf"}
	b.write("infra/main.tf", "")
	b.action = &plan.Action{Say: b.say, Keep: b.keep, Workspace: b.workspace, Kept: b.keeps, Log: b.logLines}

	// Under git rebase --exec GIT_DIR names the developer's own repository.
	git := exec.CommandContext(t.Context(), "git", "init", "--quiet", b.repo)
	git.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GIT_") })

	out, err := git.CombinedOutput()
	if err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}

	fake, err := filepath.Abs("testdata/tofu")
	if err != nil {
		t.Fatal(err)
	}

	command := filepath.Join(t.TempDir(), "tofu")

	err = os.Symlink(fake, command)
	if err != nil {
		t.Fatal(err)
	}

	tofu.SetCommand(t, command)
	b.settings = filepath.Join(filepath.Dir(command), "settings")
	b.set("FAKE_TOFU_LOG", b.log)

	return b
}

// set gives the fake a setting from now on, whose value has no single quote.
func (b *bench) set(name, value string) {
	b.t.Helper()

	file, err := os.OpenFile(b.settings, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		b.t.Fatal(err)
	}

	_, err = fmt.Fprintf(file, "%s='%s'\n", name, value)

	err = errors.Join(err, file.Close())
	if err != nil {
		b.t.Fatal(err)
	}
}

// write writes a file of the repository.
func (b *bench) write(name, content string) {
	b.t.Helper()

	path := filepath.Join(b.repo, name)

	err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(content), 0o600))
	if err != nil {
		b.t.Fatal(err)
	}
}

func (b *bench) say(text string) {
	b.said = append(b.said, text)
}

func (b *bench) logLines(lines ...string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.logged = append(b.logged, lines...)

	for _, line := range lines {
		if b.onLog != nil {
			b.onLog(line)
		}
	}
}

func (b *bench) keep(owner string, doc any) error {
	kept, ok := doc.(tofu.Kept)
	if owner != "tofu" || (doc != nil && !ok) {
		return fmt.Errorf("%s kept a %T", owner, doc)
	}

	before, _ := b.keptNow()
	b.requireWhole(before.File)
	b.requireWhole(kept.File)

	b.kept = append(b.kept, keeping{doc: kept, calls: len(b.calls())})
	b.doc = nil

	if doc == nil {
		return nil
	}

	var err error

	b.doc, err = json.Marshal(doc)

	return err
}

// requireWhole fails the test unless file, one the document names while a kill may come, holds a state. It passes for "".
func (b *bench) requireWhole(file string) {
	b.t.Helper()

	if file == "" {
		return
	}

	data, err := os.ReadFile(file)
	if err != nil || !json.Valid(data) {
		b.t.Errorf("the document names %s, which has %d bytes that are no state, %v", file, len(data), err)
	}
}

func (b *bench) keeps(_ context.Context, owner string) (json.RawMessage, error) {
	if owner != "tofu" {
		return nil, fmt.Errorf("read as %s", owner)
	}

	return b.doc, nil
}

// workspace stages the repository as a run does, with the environment a run gives a process.
func (b *bench) workspace(ctx context.Context) (*seam.Workspace, error) {
	entries, err := stagedcopy.List(ctx, b.repo)
	if err != nil {
		return nil, err
	}

	m, dir := seam.Manifest{Root: "infra"}, filepath.Join(b.t.TempDir(), "copy")

	_, err = stagedcopy.Stage(m, b.repo, dir, entries, seam.Facts{}, nil)
	if err != nil {
		return nil, err
	}

	b.open++

	w := seam.NewWorkspace(dir, filepath.Join(dir, "infra"), b.scratch, engine.ClientEnv(b.conf), seam.Facts{}, func() error {
		b.open--

		return nil
	})
	w.Providers = b.providers

	return w, nil
}

// apply carries out the step of an apply of targets. It fails the test when the step left the workspace open, let the fake's state into its lines or its error, or failed without being final.
func (b *bench) apply(ctx context.Context, targets ...string) error {
	b.t.Helper()

	p := plan.New(nil)
	tofu.Entries(p, &model.Cluster{}, tofu.ApplyArgs{Targets: targets})

	err := p.Entries()[0].Step.Do(ctx, b.action)
	if err != nil && !plan.IsFinal(err) {
		b.t.Fatalf("the step's error isn't final: %v", err)
	}

	if b.open != 0 {
		b.t.Fatalf("the step left %d workspaces open", b.open)
	}

	if strings.Contains(fmt.Sprint(b.said, b.logged, err), "serial") {
		b.t.Fatalf("the state is in what the step said, %q, logged, %q, or failed with, %v", b.said, b.logged, err)
	}

	return err
}

// requireApplied fails the test unless an apply of targets works.
func (b *bench) requireApplied(targets ...string) {
	b.t.Helper()

	err := b.apply(b.t.Context(), targets...)
	if err != nil {
		b.t.Fatalf("the apply: %v", err)
	}
}

// kill has an apply killed once tofu has written its state, so the document and the scratch directory stay as they were then.
func (b *bench) kill() {
	b.t.Helper()

	var doc json.RawMessage

	then, copied := filepath.Join(b.t.TempDir(), "scratch"), errors.New("tofu never ended its apply")

	b.onLog = func(line string) {
		if strings.HasSuffix(line, "tofu ends its apply") {
			doc, copied = b.doc, os.CopyFS(then, os.DirFS(b.scratch))
		}
	}

	_ = b.apply(b.t.Context())
	b.onLog, b.doc = nil, doc

	err := errors.Join(copied, os.RemoveAll(b.scratch), os.Rename(then, b.scratch))
	if err != nil {
		b.t.Fatal(err)
	}
}

// writes has the fake write state from now on.
func (b *bench) writes(state string) {
	b.t.Helper()

	file := filepath.Join(b.t.TempDir(), "state")

	err := os.WriteFile(file, []byte(state), 0o600)
	if err != nil {
		b.t.Fatal(err)
	}

	b.set("FAKE_TOFU_STATE", file)
}

// path is the state file of the bench's run.
func (b *bench) path() string {
	return filepath.Join(b.scratch, "terraform.tfstate")
}

// keptNow is what the module keeps now, and the state in it.
func (b *bench) keptNow() (tofu.Kept, string) {
	b.t.Helper()

	var kept tofu.Kept

	if b.doc != nil {
		err := json.Unmarshal(b.doc, &kept)
		if err != nil {
			b.t.Fatal(err)
		}
	}

	return kept, unpacked(b.t, kept.State)
}

// requireKept fails the test unless the module keeps state and no apply is in flight.
func (b *bench) requireKept(state string) {
	b.t.Helper()

	kept, got := b.keptNow()
	if got != state || kept.File != "" || kept.InFlight != "" {
		b.t.Fatalf("the module keeps the state %q, the file %q and %q in flight, want %q alone", got, kept.File, kept.InFlight, state)
	}
}

// call is one run of the fake.
type call struct {
	args  string
	dir   string
	state string // what was at the state path, "" for no file
	lock  bool   // whether the root had a dependency lock file
	env   map[string]string
	sigs  []string
}

// asks reports a run that asks which providers the root needs.
func (c call) asks() bool {
	return strings.HasPrefix(c.args, "providers") || strings.Contains(c.args, " -plugin-dir=")
}

// calls are the fake's runs so far but those that ask for the root's providers.
func (b *bench) calls() []call {
	b.t.Helper()

	return slices.DeleteFunc(b.runs(), call.asks)
}

// runs are the fake's runs so far.
func (b *bench) runs() []call {
	b.t.Helper()

	data, err := os.ReadFile(b.log)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		b.t.Fatal(err)
	}

	var calls []call

	for line := range strings.Lines(string(data)) {
		key, value, _ := strings.Cut(strings.TrimSuffix(line, "\n"), ": ")
		if key == "call" {
			calls = append(calls, call{args: value, env: map[string]string{}})

			continue
		}

		last := &calls[len(calls)-1]

		switch key {
		case "dir":
			last.dir = value
		case "state":
			last.state = value
		case "lock":
			last.lock = true
		case "signal":
			last.sigs = append(last.sigs, value)
		case "env":
			name, content, _ := strings.Cut(value, "=")
			last.env[name] = content
		}
	}

	return calls
}

// packed is a state as the module keeps it.
func packed(t *testing.T, state string) string {
	t.Helper()

	var buf bytes.Buffer

	w := gzip.NewWriter(&buf)
	_, err := io.WriteString(w, state)

	err = errors.Join(err, w.Close())
	if err != nil {
		t.Fatal(err)
	}

	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

// unpacked is the state in what the module kept, "" for none.
func unpacked(t *testing.T, stored string) string {
	t.Helper()

	if stored == "" {
		return ""
	}

	r, err := gzip.NewReader(base64.NewDecoder(base64.StdEncoding, strings.NewReader(stored)))
	if err != nil {
		t.Fatal(err)
	}

	state, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}

	return string(state)
}

// requireParts fails the test unless err has every one of parts.
func requireParts(t *testing.T, err error, parts ...string) {
	t.Helper()

	for _, part := range parts {
		if err == nil || !strings.Contains(err.Error(), part) {
			t.Fatalf("the error is %v, want one with %q", err, part)
		}
	}
}

func TestApplyRunsInitThenApply(t *testing.T) {
	b := newBench(t)
	b.requireApplied("a", "b")

	calls := b.calls()
	if len(calls) != 2 || calls[0].args != "init -input=false -no-color" || calls[1].args != "apply -input=false -auto-approve -no-color -target=a -target=b" {
		t.Fatalf("tofu ran as %+v, want init and then apply with the targets", calls)
	}

	for _, c := range calls {
		if !strings.HasSuffix(c.dir, filepath.Join("copy", "infra")) {
			t.Fatalf("tofu %s ran in %s, want the root in the copy", c.args, c.dir)
		}
	}

	if !slices.Equal(b.said, []string{"tofu ends its apply"}) {
		t.Fatalf("the step said %q, want tofu's last line that isn't blank", b.said)
	}

	for _, line := range []string{"tofu init stdout: tofu's init begins", "tofu init stderr: a warning of init", "tofu apply stdout: tofu ends its apply", "tofu apply stderr: a warning of apply"} {
		if !slices.Contains(b.logged, line) {
			t.Fatalf("the step logged %q, want %q among it", b.logged, line)
		}
	}
}

func TestApplyKeepsTheState(t *testing.T) {
	b := newBench(t)
	b.requireApplied()
	b.requireKept(written)

	// Another run has a scratch directory of its own.
	b.scratch = t.TempDir()
	b.requireApplied()

	// The two that ask for the providers find it too, since a resource in state needs one.
	for _, c := range b.runs()[4:] {
		if c.state != written {
			t.Fatalf("tofu %s found the state %q, want the kept one", c.args, c.state)
		}
	}
}

func TestApplyWithNothingKeptStartsFromNoState(t *testing.T) {
	b := newBench(t)

	err := os.WriteFile(b.path(), []byte(earlier), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	b.set("FAKE_TOFU_FAIL", "apply")

	err = b.apply(t.Context())
	if err == nil || !strings.HasSuffix(err.Error(), "\n"+noState) {
		t.Fatalf("the apply = %v, want it to end with the line %q", err, noState)
	}

	if b.calls()[0].state != "" {
		t.Fatalf("tofu init found the state %q, want none", b.calls()[0].state)
	}

	err = b.apply(t.Context())
	if err == nil || strings.Contains(err.Error(), "no state") {
		t.Fatalf("the apply from a kept state = %v, want it to fail without a word of no state", err)
	}

	b.doc = nil

	b.set("FAKE_TOFU_FAIL", "init")
	requireParts(t, b.apply(t.Context()), noState)
	b.requireKept("")
}

func TestApplyMarksItselfInFlight(t *testing.T) {
	b := newBench(t)
	b.requireApplied()

	want := []keeping{{doc: tofu.Kept{InFlight: b.path()}}, {doc: tofu.Kept{State: packed(t, written)}, calls: 2}}
	if !slices.Equal(b.kept, want) {
		t.Fatalf("the step kept %+v, want %+v", b.kept, want)
	}
}

func TestApplyAfterOneCutShort(t *testing.T) {
	const names = "the cluster may hold resources that no state names. Restore a layer with virga env snapshot restore"

	// What the next apply does. Each <file> is the file the earlier one was writing.
	type want struct {
		start   string // the state it starts from
		says    string // "" for nothing
		caveat  string // the last line of its error when tofu fails
		refusal string // its error when it fails before tofu runs
	}

	leaves := func(content string) func(string) error {
		return func(file string) error { return os.WriteFile(file, []byte(content), 0o600) }
	}

	fromLeft := want{start: later, says: "an apply never kept its state, so this one starts from what it left in <file>", caveat: "the apply started from what one that was cut short left, so " + names}
	leftNone := want{start: earlier, says: "an apply never kept its state and left none in <file>, so this one starts from the state kept before it", caveat: older}
	leftOther := want{start: earlier, says: "an apply never kept its state and what <file> holds isn't a state, so this one starts from the state kept before it", caveat: older}
	goneWhole := want{refusal: "an apply never kept its state and <file> is gone, so " + names}

	held := filepath.Join(t.TempDir(), "terraform.tfstate")

	err := leaves(earlier)(held)
	if err != nil {
		t.Fatal(err)
	}

	for name, tc := range map[string]struct {
		left func(file string) error // what the earlier apply left at its file
		kept want                    // with a state kept before it
		none want                    // without one
	}{
		"its file has a state":                {left: leaves(later), kept: fromLeft, none: fromLeft},
		"its file is empty":                   {left: leaves(""), kept: leftNone, none: want{caveat: noState}},
		"its file is gone":                    {left: func(string) error { return nil }, kept: leftNone, none: want{caveat: noState}},
		"its file is cut off":                 {left: leaves(cut), kept: leftOther, none: want{refusal: "an apply never kept its state and what <file> holds isn't a state, so " + names}},
		"its file is gone with its directory": {left: func(file string) error { return os.Remove(filepath.Dir(file)) }, kept: goneWhole, none: goneWhole},
	} {
		for where, doc := range map[string]tofu.Kept{"after none": {}, "after a state": {State: packed(t, earlier)}, "after a state in a file": {File: held}} {
			t.Run(name+" "+where, func(t *testing.T) {
				want := tc.kept
				if doc == (tofu.Kept{}) {
					want = tc.none
				}

				file := filepath.Join(t.TempDir(), "terraform.tfstate")
				doc.InFlight = file

				b := newBench(t)
				b.set("FAKE_TOFU_FAIL", "apply")

				err := errors.Join(tc.left(file), b.keep("tofu", doc))
				if err != nil {
					t.Fatal(err)
				}

				left, _ := os.ReadFile(file)
				err = b.apply(t.Context())

				if want.refusal != "" {
					if err == nil || err.Error() != strings.ReplaceAll(want.refusal, "<file>", file) {
						t.Fatalf("the apply = %v, want %q", err, want.refusal)
					}

					if len(b.runs()) != 0 || len(b.kept) != 1 || len(b.said) != 0 {
						t.Fatalf("tofu ran %d times, the step kept %+v and said %q, want none of it", len(b.runs()), b.kept[1:], b.said)
					}

					now, _ := os.ReadFile(file)
					if !bytes.Equal(now, left) {
						t.Fatalf("%s holds %q, want it as it was, %q", file, now, left)
					}

					return
				}

				if err == nil || !strings.HasSuffix(err.Error(), "\n"+want.caveat) {
					t.Fatalf("the apply = %v, want it to end with the line %q", err, want.caveat)
				}

				if strings.Join(b.said, "\n") != strings.ReplaceAll(want.says, "<file>", file) {
					t.Fatalf("the step said %q, want %q", b.said, want.says)
				}

				if b.calls()[0].state != want.start {
					t.Fatalf("tofu started from the state %q, want %q", b.calls()[0].state, want.start)
				}

				b.requireKept(written)
			})
		}
	}
}

// overAllowance is a state of 100 KiB of random bytes, as text on one line, which the fake's log can hold.
func overAllowance() string {
	random := make([]byte, 100<<10)
	_, _ = rand.Read(random)

	return `{"lineage": "` + base64.StdEncoding.EncodeToString(random) + `"}`
}

func TestApplyOverTheAllowance(t *testing.T) {
	large, repeated := overAllowance(), `{"lineage": "`+strings.Repeat("a", 100<<10)+`"}`

	b := newBench(t)
	b.writes(large)

	err := b.apply(t.Context())
	requireParts(t, err, fmt.Sprintf("%d bytes", len(packed(t, large))), "64 KiB", "stays in "+b.path())

	if strings.Contains(err.Error(), large[:32]) {
		t.Fatalf("the state is in the error %v", err)
	}

	left, err := os.ReadFile(b.path())
	if err != nil || string(left) != large {
		t.Fatalf("the state file holds %d bytes, %v, want the state", len(left), err)
	}

	first := tofu.Kept{File: b.path()}

	kept, _ := b.keptNow()
	if kept != first {
		t.Fatalf("the module keeps %+v, want %+v", kept, first)
	}

	b.writes(repeated)
	b.scratch, b.said = t.TempDir(), nil
	b.requireApplied()

	if b.calls()[2].state != large {
		t.Fatal("the next apply didn't start from the state in the file")
	}

	if !slices.Equal(b.said, []string{"tofu ends its apply"}) {
		t.Fatalf("the next apply said %q, want nothing of one that was cut short", b.said)
	}

	started := b.path() + ".started"

	marked := tofu.Kept{File: started, InFlight: b.path()}
	if b.kept[2].doc != marked {
		t.Fatalf("the next apply was marked with %+v, want %+v", b.kept[2].doc, marked)
	}

	b.requireKept(repeated)

	_, err = os.Stat(started)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s: %v, want it gone once another state is kept", started, err)
	}
}

func TestApplyLosesNoStateOverTheAllowance(t *testing.T) {
	large := overAllowance()

	for name, next := range map[string]func(b *bench){
		"killed once tofu emptied the file": (*bench).kill,
		"the state can't be put back": func(b *bench) {
			away := filepath.Join(b.t.TempDir(), "scratch")
			moved := errors.New("tofu never ended its apply")

			b.onLog = func(line string) {
				if strings.HasSuffix(line, "tofu ends its apply") {
					moved = os.Rename(b.scratch, away)
				}
			}

			requireParts(b.t, b.apply(b.t.Context()), "tofu left the state file empty", "can't be put back in "+b.path()+": ")

			b.onLog = nil

			err := errors.Join(moved, os.Rename(away, b.scratch))
			if err != nil {
				b.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.writes(large)
			requireParts(t, b.apply(t.Context()), "over the allowance")

			b.writes("")
			next(b)

			left, err := os.ReadFile(b.path())
			if err != nil || len(left) != 0 {
				t.Fatalf("the state file has %d bytes, %v, want it as tofu emptied it", len(left), err)
			}

			b.writes(later)
			b.requireApplied()

			calls := b.calls()
			if calls[len(calls)-1].state != large {
				t.Fatalf("the apply after it started from a state of %d bytes, want the %d kept before", len(calls[len(calls)-1].state), len(large))
			}

			b.requireKept(later)
		})
	}
}

func TestApplyWhoseStateFileIsGone(t *testing.T) {
	dir := t.TempDir()
	gone, broken := filepath.Join(dir, "gone"), filepath.Join(dir, "broken")

	err := os.WriteFile(broken, []byte(cut), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	for name, tc := range map[string]struct {
		kept tofu.Kept
		is   string
	}{
		"gone":                     {tofu.Kept{File: gone}, gone + ", which held it, is gone"},
		"gone after one cut short": {tofu.Kept{File: gone, InFlight: filepath.Join(dir, "absent")}, gone + ", which held it, is gone"},
		"cut off":                  {tofu.Kept{File: broken}, broken + ", which held it, holds none"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)

			doc, err := json.Marshal(tc.kept)
			if err != nil {
				t.Fatal(err)
			}

			b.doc = doc

			want := "tofu's state is over the allowance and " + tc.is + ", so the cluster may hold resources that no state names. Restore a layer with virga env snapshot restore"

			err = b.apply(t.Context())
			if err == nil || err.Error() != want {
				t.Fatalf("the apply = %v, want %q", err, want)
			}

			b.requireNothingRan()

			if len(b.said) != 0 {
				t.Fatalf("the step said %q, want nothing", b.said)
			}
		})
	}
}

func TestApplyReadsAnOlderDocument(t *testing.T) {
	large, file := overAllowance(), filepath.Join(t.TempDir(), "terraform.tfstate")

	err := os.WriteFile(file, []byte(large), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	b := newBench(t)
	b.doc = json.RawMessage(`{"in_flight": "` + file + `"}`)
	b.requireApplied()

	if b.calls()[0].state != large {
		t.Fatalf("tofu started from a state of %d bytes, want the %d in the file", len(b.calls()[0].state), len(large))
	}

	b.requireKept(written)
}

func TestApplyPassesWithAStartedFileItCannotRemove(t *testing.T) {
	b := newBench(t)

	// A directory with something in it can't be removed as a file is.
	err := os.MkdirAll(filepath.Join(b.path()+".started", "in"), 0o700)
	if err != nil {
		t.Fatal(err)
	}

	b.requireApplied()
	b.requireKept(written)
}

func TestApplyKeepsAStateThatTofuEmptied(t *testing.T) {
	large := overAllowance()

	for name, tc := range map[string]struct{ start, kept string }{
		"a kept state":               {start: written, kept: written},
		"a state over the allowance": {start: large},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.writes(tc.start)

			// One over the allowance stays in this apply's file and fails it.
			err := b.apply(t.Context())
			if (err == nil) != (tc.kept != "") {
				t.Fatalf("the first apply = %v", err)
			}

			b.scratch = t.TempDir()
			b.writes("")
			requireParts(t, b.apply(t.Context()), "tofu left the state file empty", "the state the apply started from is back in "+b.path())

			kept, state := b.keptNow()
			if state != tc.kept || kept.InFlight != b.path() {
				t.Fatalf("the module keeps a state of %d bytes with %q in flight, want %d bytes and %q", len(state), kept.InFlight, len(tc.kept), b.path())
			}

			data, err := os.ReadFile(b.path())
			if err != nil || string(data) != tc.start {
				t.Fatalf("the state file has %d bytes, %v, want the %d the apply started from", len(data), err, len(tc.start))
			}

			b.scratch = t.TempDir()
			b.writes(later)
			b.requireApplied()

			if b.calls()[4].state != tc.start {
				t.Fatalf("the next apply started from a state of %d bytes, want the %d the last one started from", len(b.calls()[4].state), len(tc.start))
			}

			b.requireKept(later)
		})
	}
}

func TestApplyThatCannotPutTheStateBack(t *testing.T) {
	b := newBench(t)
	b.requireApplied()

	b.onLog = func(line string) {
		if strings.HasSuffix(line, "tofu ends its apply") {
			_ = os.RemoveAll(b.scratch)
		}
	}

	requireParts(t, b.apply(t.Context()), "tofu left the state file empty", "can't be put back in "+b.path()+": ")

	kept, state := b.keptNow()
	if state != written || kept.InFlight != b.path() {
		t.Fatalf("the module keeps the state %q with %q in flight, want what the apply was marked with", state, kept.InFlight)
	}
}

func TestApplyNeverKeepsAFileThatIsNoState(t *testing.T) {
	for name, start := range map[string]string{"from a state": written, "from no state": ""} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)

			if start != "" {
				b.requireApplied()
			}

			broken := b.path() + ".broken"

			err := os.WriteFile(broken, []byte("an older one"), 0o600)
			if err != nil {
				t.Fatal(err)
			}

			b.writes(cut)
			err = b.apply(t.Context())
			requireParts(t, err, "tofu left a state file that isn't a state, moved to "+broken)

			data, readErr := os.ReadFile(broken)
			if readErr != nil || string(data) != cut {
				t.Fatalf("%s holds %q, %v, want what tofu left", broken, data, readErr)
			}

			if start == "" {
				requireParts(t, err, noState)
				b.requireKept("")

				return
			}

			requireParts(t, err, "the state the apply started from is back in "+b.path())

			kept, state := b.keptNow()
			if state != start || kept.InFlight != b.path() {
				t.Fatalf("the module keeps the state %q with %q in flight, want %q and %q", state, kept.InFlight, start, b.path())
			}

			b.writes(later)
			b.requireApplied()

			calls := b.calls()
			if calls[len(calls)-1].state != start {
				t.Fatalf("the next apply started from the state %q, want %q", calls[len(calls)-1].state, start)
			}
		})
	}
}

func TestApplyThatCannotMoveABrokenStateAside(t *testing.T) {
	b := newBench(t)
	b.requireApplied()

	// No file can be renamed over a directory.
	err := os.Mkdir(b.path()+".broken", 0o700)
	if err != nil {
		t.Fatal(err)
	}

	b.writes(cut)
	requireParts(t, b.apply(t.Context()), "tofu left a state file that isn't a state", "the state the apply started from was not put back", b.path()+".broken")

	kept, state := b.keptNow()
	if state != written || kept.InFlight != b.path() {
		t.Fatalf("the module keeps the state %q with %q in flight, want what the apply was marked with", state, kept.InFlight)
	}
}

func TestApplySavesAnErroredState(t *testing.T) {
	b := newBench(t)
	b.set("FAKE_TOFU_FAIL", "apply")

	first, second := filepath.Join(b.scratch, "errored.tfstate"), filepath.Join(b.scratch, "errored.tfstate.1")

	b.set("FAKE_TOFU_ERRORED", earlier)
	requireParts(t, b.apply(t.Context()), "tofu apply: exit status 1", "The state tofu couldn't save is in "+first+". Restore a layer with virga env snapshot restore")

	b.set("FAKE_TOFU_ERRORED", later)
	requireParts(t, b.apply(t.Context()), "The state tofu couldn't save is in "+second+". Restore a layer with virga env snapshot restore")

	for path, state := range map[string]string{first: earlier, second: later} {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != state {
			t.Fatalf("%s holds %q, %v, want %q", path, data, err, state)
		}
	}
}

func TestApplyLeavesTheStateOfTheRepositoryOut(t *testing.T) {
	files := map[string]string{
		"infra/terraform.tfstate":                          `{"lineage": "production"}`,
		"infra/errored.tfstate":                            `{"lineage": "production's errored"}`,
		"infra/terraform.tfstate.backup":                   "production before",
		"infra/terraform.tfstate.d/prod/terraform.tfstate": "production's workspace",
		"infra/.terraform/terraform.tfstate":               "production's backend",
	}

	b := newBench(t)
	for name, content := range files {
		b.write(name, content)
	}

	b.requireApplied()
	b.requireKept(written)

	if b.calls()[0].state != "" {
		t.Fatalf("tofu started from the state %q, want none", b.calls()[0].state)
	}

	if !slices.Contains(b.logged, "tofu apply: left terraform.tfstate, terraform.tfstate.backup, terraform.tfstate.d, errored.tfstate out of the staged root, since Virga keeps the state") {
		t.Fatalf("the step logged %q, want what it left out among it", b.logged)
	}

	for name, content := range files {
		data, err := os.ReadFile(filepath.Join(b.repo, name))
		if err != nil || string(data) != content {
			t.Fatalf("the repository's %s holds %q, %v, want %q", name, data, err, content)
		}
	}
}

func TestApplyKeepsTheStateOfAFailedApply(t *testing.T) {
	b := newBench(t)
	b.set("FAKE_TOFU_FAIL", "apply")
	b.set("FAKE_TOFU_EXIT", "3")

	requireParts(t, b.apply(t.Context()), "tofu apply: exit status 3", "a warning of apply\nError: the fake's apply fails")
	b.requireKept(written)
}

func TestApplyGivesTofuTheListedEnvironmentAlone(t *testing.T) {
	home, temp := t.TempDir(), os.TempDir()
	userConfig := filepath.Join(home, ".tofurc")

	err := os.WriteFile(userConfig, []byte("provider_installation {\n  dev_overrides {\n    \"lxc/incus\" = \"/src/provider\"\n  }\n}\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	b := newBench(t)
	plugins := filepath.Join(os.Getenv("XDG_CACHE_HOME"), "virga", "tofu", "plugins")
	config := filepath.Join(b.scratch, "virga.tofurc")

	want := map[string]string{
		"HOME": home, "TMPDIR": temp,
		"HTTP_PROXY": "http://a.invalid", "HTTPS_PROXY": "http://b.invalid", "NO_PROXY": "c.invalid",
		"http_proxy": "http://d.invalid", "https_proxy": "http://e.invalid", "no_proxy": "f.invalid",
		"SSL_CERT_FILE": "/certs/ca.pem", "SSL_CERT_DIR": "/certs",
	}

	for name, value := range want {
		t.Setenv(name, value)
	}

	for _, name := range []string{"AWS_SECRET_ACCESS_KEY", "TF_VAR_app_token", "TF_CLI_ARGS", "TF_WORKSPACE", "INCUS_REMOTE", "INCUS_PROJECT", "INCUS_ADDR", "INCUS_TOKEN"} {
		t.Setenv(name, "production")
	}

	t.Setenv("TF_CLI_CONFIG_FILE", userConfig)
	b.requireApplied()

	maps.Copy(want, map[string]string{
		"PATH": os.Getenv("PATH"), "INCUS_CONF": "/conf", "INCUS_GLOBAL_CONF": "/conf/global",
		"TF_CLI_CONFIG_FILE": config, "TF_PLUGIN_CACHE_DIR": plugins, "TF_IN_AUTOMATION": "1",
	})

	for _, c := range b.runs() {
		want["TF_DATA_DIR"] = filepath.Join(b.scratch, "data")
		if c.asks() {
			want["TF_DATA_DIR"] = filepath.Join(b.scratch, "providers", "data")
		}

		// The fake's shell sets these itself.
		maps.DeleteFunc(c.env, func(name, _ string) bool { return slices.Contains([]string{"PWD", "OLDPWD", "SHLVL", "_"}, name) })

		if !maps.Equal(c.env, want) {
			t.Errorf("tofu %s got the variables %q, want %q with the test's values", c.args, slices.Sorted(maps.Keys(c.env)), slices.Sorted(maps.Keys(want)))
		}
	}

	content, err := os.ReadFile(config)
	if err != nil || string(content) != "provider_installation { direct {} }\n" {
		t.Errorf("tofu's CLI configuration is %q, %v, want providers from their registry alone", content, err)
	}

	// tofu refuses a plugin cache that isn't there.
	_, err = os.Stat(plugins)
	if err != nil {
		t.Error(err)
	}
}

func TestApplyRefusesAProviderTheManifestDoesNotName(t *testing.T) {
	b := newBench(t)
	b.write("infra/.terraform.lock.hcl", "")
	b.set("FAKE_TOFU_PROVIDERS", "registry.opentofu.org/lxc/incus terraform.io/builtin/terraform registry.opentofu.org/hashicorp/random")

	err := b.apply(t.Context())
	if err == nil || err.Error() != secondProvider {
		t.Fatalf("the apply = %v, want %q", err, secondProvider)
	}

	b.requireNothingApplied()

	b.providers = []string{"lxc/incus", "random", "acme/unneeded"}
	b.requireApplied()

	if !b.calls()[0].lock {
		t.Fatal("tofu init found no lock file, want the repository's")
	}
}

func TestApplyStopsWhenTofuNamesNoProviders(t *testing.T) {
	b := newBench(t)
	b.set("FAKE_TOFU_PROVIDERS", " ")

	requireParts(t, b.apply(t.Context()), "tofu providers names none, though tofu init looked for one, so nothing was applied")

	b.set("FAKE_TOFU_FAIL", "providers")

	// The init before it fails for every root that needs a provider, so either may have the cause.
	requireParts(t, b.apply(t.Context()), "tofu init: exit status 1", "Failed to query available provider packages", "tofu providers: exit status 1", "the fake's providers fails")
	b.requireNothingApplied()
}

// requireNothingApplied fails the test if tofu ran for more than to ask for the root's providers, or the step kept anything.
func (b *bench) requireNothingApplied() {
	b.t.Helper()

	if len(b.calls()) != 0 || len(b.kept) != 0 {
		b.t.Fatalf("tofu ran as %+v and the step kept %+v, want neither", b.calls(), b.kept)
	}
}

// requireNothingRan fails the test if tofu ran at all or the step kept anything.
func (b *bench) requireNothingRan() {
	b.t.Helper()
	b.requireNothingApplied()

	if len(b.runs()) != 0 {
		b.t.Fatalf("tofu ran as %+v, want no run", b.runs())
	}
}

func TestApplyRefusesAnOverrideFileOfItsName(t *testing.T) {
	for _, name := range []string{"virga_override.tf", "virga_override.tofu", "virga_override.tf.json", "virga_override.tofu.json"} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.write("infra/"+name, "")

			requireParts(t, b.apply(t.Context()), "the repository's root has a "+name)
			b.requireNothingRan()
		})
	}
}

func TestApplyRefusesAnOverridesBackend(t *testing.T) {
	const sets = " sets a backend in an override file, which would take the place of Virga's local one. Keep the backend in the root's own files"

	for name, tc := range map[string]struct{ content, refusal string }{
		"zzz_override.tf":      {"terraform {\n  backend \"http\" {}\n}\n", sets},
		"zzz_override.tf.json": {`{"terraform": [{"required_version": ">= 1.10"}, {"backend": {"http": {}}}]}`, sets},
		"override.tofu":        {"terraform {\n  cloud {}\n}\n", sets},
		"cut_override.tf":      {"terraform {", " can't be read as an override file: 1,"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.write("infra/"+name, tc.content)

			requireParts(t, b.apply(t.Context()), name+tc.refusal)
			b.requireNothingRan()
		})
	}

	b := newBench(t)
	b.write("infra/aaa_override.tf", "terraform {\n  required_version = \">= 1.10\"\n}\n")
	b.write("infra/.zzz_override.tf", "terraform {\n  backend \"http\" {}\n}\n")
	b.write("infra/module/zzz_override.tf", "terraform {\n  backend \"http\" {}\n}\n")
	b.requireApplied()
}

func TestApplyStopsWhenTofuChoseAnotherBackend(t *testing.T) {
	for name, tc := range map[string]struct{ backend, refusal string }{
		"http":            {`{"type": "http", "config": {"password": "hunter2"}}`, "tofu chose the backend http, not Virga's local one"},
		"local elsewhere": {`{"type": "local", "config": {"path": "/elsewhere/terraform.tfstate"}}`, "tofu chose the backend local, not Virga's local one"},
		"none":            {"null", "tofu recorded no backend"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.set("FAKE_TOFU_BACKEND", tc.backend)

			err := b.apply(t.Context())
			requireParts(t, err, tc.refusal+", so nothing was applied")

			if strings.Contains(err.Error(), "hunter2") {
				t.Fatalf("the backend's password is in the error %v", err)
			}

			if len(b.calls()) != 1 {
				t.Fatalf("tofu ran as %+v, want init alone", b.calls())
			}

			b.requireKept("")
		})
	}
}

func TestApplyInterrupted(t *testing.T) {
	// A process started with SIGINT ignored passes that on, unless it takes the signal itself.
	taken := make(chan os.Signal, 1)
	signal.Notify(taken, os.Interrupt)
	defer signal.Stop(taken)

	b := newBench(t)
	b.set("FAKE_TOFU_HANG", "1")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	b.onLog = func(line string) {
		if strings.HasSuffix(line, "tofu hangs") {
			cancel()
		}
	}

	err := b.apply(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("the interrupted apply = %v, want %v", err, context.Canceled)
	}

	if !slices.Equal(b.calls()[1].sigs, []string{"INT"}) {
		t.Fatalf("tofu got the signals %q, want INT", b.calls()[1].sigs)
	}

	b.requireKept(written)
}

func TestGates(t *testing.T) {
	c, err := model.Load("../test/models/clustered.json", module.Codec([]module.Module{incusos.Module{}, cluster.Module{}}))
	if err != nil {
		t.Fatal(err)
	}

	newBench(t)

	p := plan.New(nil)
	tofu.Apply.With(tofu.ApplyArgs{}).Plan(p, c)

	gates := p.Gates()
	if len(gates) != 2 || gates[0].Name != "tofu runs on an environment" || gates[1].Name != "tofu is installed" {
		t.Fatalf("the gates are %+v", gates)
	}

	for _, g := range gates {
		err := g.Check(c)
		if err != nil {
			t.Fatalf("the gate %s on an environment: %v", g.Name, err)
		}
	}

	incusos.From(c).Virtual = false
	requireParts(t, gates[0].Check(c), c.Topology.Name+" is a real cluster. Run tofu in your own root there")

	tofu.SetCommand(t, "tofu")
	t.Setenv("PATH", "")
	requireParts(t, gates[1].Check(c), "mise install")
}

func TestEntriesAddsToAnotherPlan(t *testing.T) {
	p := plan.New(nil)
	p.Step(plan.Step{Name: "before", Do: func(context.Context, *plan.Action) error { return nil }})

	for _, targets := range [][]string{{"a"}, {"b", "c"}} {
		tofu.Entries(p, &model.Cluster{}, tofu.ApplyArgs{Targets: targets})
	}

	var names []string
	for _, e := range p.Entries() {
		names = append(names, e.Name())
	}

	want := []string{"before", "tofu apply -target=a", "tofu apply -target=b -target=c"}
	if !slices.Equal(names, want) {
		t.Fatalf("the entries are %q, want %q", names, want)
	}

	err := p.Validate()
	if err != nil {
		t.Fatalf("the plan with two applies: %v", err)
	}
}

func TestEntriesNumbersASecondApply(t *testing.T) {
	p := plan.New(nil)

	want := []struct{ name, command string }{
		{"tofu apply -target=a", "tofu apply -target=a"},
		{"tofu apply -target=b", "tofu apply -target=b"},
		{"tofu apply -target=a (2)", "tofu apply -target=a"},
		{"tofu apply -target=a (3)", "tofu apply -target=a"},
	}

	for _, target := range []string{"a", "b", "a", "a"} {
		tofu.Entries(p, &model.Cluster{}, tofu.ApplyArgs{Targets: []string{target}})
	}

	for i, e := range p.Entries() {
		if e.Name() != want[i].name || e.Step.Say != "run "+want[i].command+" on a staged copy of the repository" {
			t.Errorf("step %d is %q and says %q, want %q and the command %q", i, e.Name(), e.Step.Say, want[i].name, want[i].command)
		}
	}

	err := p.Validate()
	if err != nil {
		t.Fatalf("the plan with four applies: %v", err)
	}
}
