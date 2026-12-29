package tofu

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/process"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/seam"
)

// allowance is how many bytes a state may take as the module keeps it.
const allowance = 64 * 1024

// stderrTail is how many of its last stderr lines a failure of tofu gives.
const stderrTail = 20

// erroredFile is where tofu writes a state it couldn't save, in the directory it runs in.
const erroredFile = "errored.tfstate"

// interruptGrace is how long tofu may take to end once it is interrupted, before it is killed.
const interruptGrace = 30 * time.Second

// fromNoState ends the error of an apply that started from no state.
const fromNoState = "the apply started from no state. If this cluster holds the root's resources already, their state is lost, and restoring a layer brings back a cluster and a state that match"

// restoreLayer is the way out for a cluster whose state is lost.
const restoreLayer = "Restore a layer with virga env snapshot restore"

// unnamed ends the error of an apply that has lost the state of an earlier one.
const unnamed = "the cluster may hold resources that no state names. " + restoreLayer

// fromOlderState ends the error of an apply that started from the state before one that was cut short.
const fromOlderState = "the apply started from the state kept before one that was cut short, so " + unnamed

// fromLeftState ends the error of an apply that started from what one that was cut short left.
const fromLeftState = "the apply started from what one that was cut short left, so " + unnamed

// passed are the variables tofu gets of the workspace's environment: what it, git and its plugins need to run and to fetch a provider, and the client configuration made for the step.
var passed = []string{
	"PATH", "HOME", "TMPDIR",
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy",
	"SSL_CERT_FILE", "SSL_CERT_DIR",
	"INCUS_CONF", "INCUS_GLOBAL_CONF",
}

// cliConfig is tofu's CLI configuration, which has a provider come from its registry and from no directory of the root's or the user's.
const cliConfig = "provider_installation { direct {} }\n"

// command is what runs as tofu. Tests set it.
var command = "tofu"

// ApplyArgs are the arguments of an apply, for [Apply] and for [Entries]. The
// zero value applies all of the root.
type ApplyArgs struct {
	// Targets are the addresses of the resources to apply, such as
	// "incus_instance.app". tofu gets each one as -target, so it applies
	// only that resource and what the resource depends on. On the command
	// line, each one is a --target flag.
	Targets []string `flag:"target" help:"Apply only this resource and what it depends on, as -target of tofu does. Can be given more than once"`
}

// Kept is the document that the module keeps about an environment. It has the
// state of tofu, so that the next apply starts from what the last one left. The
// step of an apply saves the document before tofu runs and again after it. A
// module of your own doesn't read it.
type Kept struct {
	// State is the content of tofu's state file, compressed with gzip and
	// then encoded as base64. It is "" when File has the state, and when
	// there is no state.
	State string `json:"state,omitempty"`

	// File is the path of a file that holds the state. The module sets it
	// in place of State when State takes more than 64 KiB. The apply that
	// left such a state fails, and its error names the file.
	File string `json:"file,omitempty"`

	// InFlight is the path of the state file that tofu writes while an
	// apply runs. The module sets it before tofu starts and clears it when
	// it saved the state that tofu left. If an apply finds it set, an
	// earlier apply ended before that. The apply then starts from the state
	// in this file, or from State or File when this file has no state.
	InFlight string `json:"in_flight,omitempty"`
}

// Apply is the operation virga tofu apply. It applies the OpenTofu code of the
// repository to an environment, with tofu init and tofu apply. tofu runs on the
// staged copy, which is a copy of the repository that Virga makes for the run.
// The operation refuses a real cluster.
//
// To run it from Go, make an intent with its method With. An intent is the
// operation with its arguments:
//
//	tofu.Apply.With(tofu.ApplyArgs{})
//
// Give the intent to [hosaka.cc/virga/layer.New] to build a layer with it, or
// to Do of [hosaka.cc/virga/harness.Cluster] to run it in a test. The plan of
// the operation is what [Entries] adds.
var Apply = op.New(applySpec)

// applySpec is what declares Apply: its help and its plan.
var applySpec = op.Spec[ApplyArgs]{
	Name:    "apply",
	Summary: "Apply the repository's OpenTofu code to an environment",
	Description: `Apply the repository's OpenTofu code to an environment, with tofu init and tofu apply. A
real cluster is refused. For that one, run tofu in your repository yourself.

Virga works on a copy of the files that git lists in your repository. In the copy it
writes the files with the settings of the cluster, such as addresses, for the machines
of the environment. virga/ says which files these are. Virga keeps the state of tofu
with the environment.`,
	Examples: []string{"virga tofu apply", "virga tofu apply --target incus_instance.app"},
	Plan:     Entries,
}

// Entries adds the entries of an apply to the plan p: two gates and one step.
// Call it in the plan of an operation of your own module, or in a method that
// adds to the plan of another operation, to apply the root or a part of it
// between your own steps:
//
//	tofu.Entries(p, c, tofu.ApplyArgs{Targets: []string{"incus_instance.db"}})
//
// The gates fail before any step of the plan runs. A plan gets each gate once,
// however often you call Entries:
//
//   - "tofu runs on an environment" fails on a real cluster. It reads the part
//     of the incusos module, so the setup must load [incusos.Module].
//   - "tofu is installed" fails when no tofu is on the PATH.
//
// The step is named "tofu apply", with a -target= for each of the Targets of a.
// If p has an entry of that name already, the name gets a number, as in "tofu
// apply (2)". The step makes the staged copy, which is a copy of the files that
// git lists in the repository, and runs tofu init and tofu apply -auto-approve
// in its root. tofu starts from the state that the module keeps about the
// environment, and the step keeps the state that tofu left, also when tofu
// failed. If tofu fails, the step fails at once, and its error has the last
// lines that tofu wrote to stderr.
//
// The step asks Virga for the staged copy. Virga gives it only when the module
// that owns the operation, or a module that takes part in it, has the method
// StagedCopy of [seam.User]. So give your own module that method.
//
// Entries doesn't use the model c.
func Entries(p *plan.Plan, _ *model.Cluster, a ApplyArgs) {
	gate(p, "tofu runs on an environment", onEnvironment)
	gate(p, "tofu is installed", installed)

	targets := make([]string, 0, len(a.Targets))
	for _, target := range a.Targets {
		targets = append(targets, "-target="+target)
	}

	name := strings.Join(append([]string{"tofu apply"}, targets...), " ")

	p.Step(plan.Step{
		Name: stepName(p, name),
		Say:  "run " + name + " on a staged copy of the repository",
		Do:   func(ctx context.Context, act *plan.Action) error { return plan.Final(apply(ctx, act, targets)) },
	})
}

// stepName is name, or name with the first number after it that makes a name no entry of p has.
func stepName(p *plan.Plan, name string) string {
	free := name

	for i := 2; slices.ContainsFunc(p.Entries(), func(e plan.Entry) bool { return e.Name() == free }); i++ {
		free = fmt.Sprintf("%s (%d)", name, i)
	}

	return free
}

// gate adds a gate unless p has it, since a plan may hold more than one apply.
func gate(p *plan.Plan, name string, check model.Check) {
	if !slices.ContainsFunc(p.Gates(), func(g model.NamedCheck) bool { return g.Name == name }) {
		p.Gate(name, check)
	}
}

// onEnvironment refuses a real cluster, by its topology's name when it has one.
func onEnvironment(c *model.Cluster) error {
	if incusos.From(c).Virtual {
		return nil
	}

	name := "this"
	if c.Topology != nil {
		name = c.Topology.Name
	}

	return fmt.Errorf("%s is a real cluster. Run tofu in your own root there", name)
}

// installed refuses when there is no tofu to run.
func installed(*model.Cluster) error {
	_, err := exec.LookPath(command)
	if err != nil {
		return errors.New("tofu isn't on the path. Run mise install")
	}

	return nil
}

// apply stages the repository and runs tofu there from the state the module keeps, then keeps the state tofu left, whether tofu failed or not.
func apply(ctx context.Context, a *plan.Action, targets []string) (err error) {
	w, err := a.Workspace(ctx)
	if err != nil {
		return err
	}

	defer func() { err = errors.Join(err, w.Close()) }()

	err = refuseOverrides(w.Root)
	if err != nil {
		return err
	}

	err = removeStates(a, w.Root)
	if err != nil {
		return err
	}

	state, caveat, err := startingState(ctx, a)
	if err != nil {
		return err
	}

	err = refuseProviders(ctx, a, w, state)
	if err != nil {
		return err
	}

	file := filepath.Join(w.Scratch, "terraform.tfstate")

	err = markInFlight(a, file, state)
	if err != nil {
		return err
	}

	err = errors.Join(initAndApply(ctx, a, w, file, targets), keepState(a, file, state), saveErrored(w.Root, w.Scratch))
	if err != nil && caveat != "" {
		return fmt.Errorf("%w\n%s", err, caveat)
	}

	return err
}

// startingState is the state an apply starts from: what an apply that never kept its state left in its file, else the state kept before it, else none, which is empty. After such an apply it says which of the first two it is, and it fails when a state there was can't be read. caveat ends the apply's error when the state may lack what the cluster holds, so after such an apply and for none.
func startingState(ctx context.Context, a *plan.Action) (state []byte, caveat string, err error) {
	doc, err := a.Kept(ctx, moduleName)
	if err != nil {
		return nil, "", err
	}

	var kept Kept

	if len(doc) > 0 {
		err = json.Unmarshal(doc, &kept)
		if err != nil {
			return nil, "", fmt.Errorf("what tofu kept: %w", err)
		}
	}

	var left []byte

	if kept.InFlight != "" {
		left, err = leftState(kept.InFlight)
		if err != nil {
			return nil, "", err
		}

		if isState(left) {
			a.Say("an apply never kept its state, so this one starts from what it left in " + kept.InFlight)

			return left, fromLeftState, nil
		}
	}

	state, err = keptState(kept)

	switch {
	case err != nil:
		return nil, "", err
	case len(state) == 0 && len(left) > 0:
		return nil, "", fmt.Errorf("an apply never kept its state and what %s holds isn't a state, so %s", kept.InFlight, unnamed)
	case len(state) == 0:
		return nil, fromNoState, nil
	case kept.InFlight == "":
		return state, "", nil
	}

	why := "left none in " + kept.InFlight
	if len(left) > 0 {
		why = fmt.Sprintf("what %s holds isn't a state", kept.InFlight)
	}

	a.Say(fmt.Sprintf("an apply never kept its state and %s, so this one starts from the state kept before it", why))

	return state, fromOlderState, nil
}

// keptState is the state that kept has, in itself or in its file, empty for none. It fails when the file doesn't hold it any more.
func keptState(kept Kept) ([]byte, error) {
	if kept.File == "" {
		state, err := unpack(kept.State)
		if err != nil {
			return nil, fmt.Errorf("the state tofu kept: %w", err)
		}

		return state, nil
	}

	state, err := os.ReadFile(kept.File)

	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("tofu's state is over the allowance and %s, which held it, is gone, so %s", kept.File, unnamed)
	case err != nil:
		return nil, err
	case !isState(state):
		return nil, fmt.Errorf("tofu's state is over the allowance and %s, which held it, holds none, so %s", kept.File, unnamed)
	default:
		return state, nil
	}
}

// leftState is the content of the state file of an apply that never kept its state, empty when tofu wrote none. It fails when the file's directory is gone.
func leftState(file string) ([]byte, error) {
	state, err := os.ReadFile(file)
	if !errors.Is(err, fs.ErrNotExist) {
		return state, err
	}

	_, err = os.Stat(filepath.Dir(file))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("an apply never kept its state and %s is gone, so %s", file, unnamed)
	}

	return nil, err
}

// markInFlight makes state the content of file, which is removed for none, and keeps that tofu is writing it. A state over the allowance is also written to a second file, which the document names, so tofu never writes the only copy.
func markInFlight(a *plan.Action, file string, state []byte) error {
	mark := Kept{InFlight: file}

	if len(state) == 0 {
		err := os.Remove(file)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}

		return a.Keep(moduleName, mark)
	}

	stored, err := pack(state)
	if err != nil {
		return err
	}

	if len(stored) > allowance {
		mark.File = startedFile(file)

		err = writeState(mark.File, state)
		if err != nil {
			return err
		}
	} else {
		mark.State = stored
	}

	err = writeState(file, state)
	if err != nil {
		return err
	}

	return a.Keep(moduleName, mark)
}

// startedFile is where a state over the allowance is while an apply that started from it has tofu write file.
func startedFile(file string) string {
	return file + ".started"
}

// writeState makes state the content of file, whole or not at all, through a temporary file of mode 0600 renamed over it.
func writeState(file string, state []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(file), "."+filepath.Base(file)+".*")
	if err != nil {
		return err
	}

	defer os.Remove(tmp.Name())

	_, err = tmp.Write(state)

	err = errors.Join(err, tmp.Sync(), tmp.Close())
	if err != nil {
		return err
	}

	return os.Rename(tmp.Name(), file)
}

// isState reports whether content is a JSON object, as a state is and a file that was cut off isn't.
func isState(content []byte) bool {
	return json.Valid(content) && bytes.HasPrefix(bytes.TrimSpace(content), []byte("{"))
}

// keepState keeps the state tofu left in file. One over the allowance stays there, which is what is kept of it, and fails the apply.
func keepState(a *plan.Action, file string, started []byte) error {
	state, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	if !isState(state) {
		return keepWithoutState(a, file, state, started)
	}

	stored, err := pack(state)
	if err != nil {
		return err
	}

	kept := Kept{State: stored}

	var over error

	if len(stored) > allowance {
		kept = Kept{File: file}
		over = fmt.Errorf("tofu's state takes %d bytes as stored, over the allowance of %d KiB. The state stays in %s", len(stored), allowance/1024, file)
	}

	err = a.Keep(moduleName, kept)
	if err != nil {
		return errors.Join(over, err)
	}

	removeStarted(a, startedFile(file))

	return over
}

// removeStarted removes file, the state an apply started from, once the document names another. One that stays does no harm, so it is only logged.
func removeStarted(a *plan.Action, file string) {
	err := os.Remove(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		a.Log(fmt.Sprintf("tofu apply: the state the apply started from stays: %v", err))
	}
}

// keepWithoutState ends an apply whose tofu left no state in file: content that isn't one, or none when file is empty or gone.
func keepWithoutState(a *plan.Action, file string, content, started []byte) error {
	left := "tofu left the state file empty or gone"

	if len(content) > 0 {
		left = "tofu left a state file that isn't a state"
		broken := file + ".broken"

		err := os.Rename(file, broken)

		switch {
		case err != nil && len(started) > 0:
			return fmt.Errorf("%s and can't be moved aside, so the state the apply started from was not put back: %w", left, err)
		case err != nil:
			return fmt.Errorf("%s and can't be moved aside: %w", left, err)
		}

		left += ", moved to " + broken
	}

	if len(started) > 0 {
		return putBack(left, file, started)
	}

	err := a.Keep(moduleName, nil)
	if len(content) > 0 {
		return errors.Join(errors.New(left), err)
	}

	return err
}

// putBack makes started, the state an apply started from, the content of file again. It is the apply's error, which begins with what tofu left there.
func putBack(left, file string, started []byte) error {
	err := writeState(file, started)
	if err != nil {
		return fmt.Errorf("%s, and the state the apply started from can't be put back in %s: %w", left, file, err)
	}

	return fmt.Errorf("%s, and the state the apply started from is back in %s", left, file)
}

// saveErrored moves the state tofu couldn't save out of the staged root, which the next staging empties. Its error names where that state is and the way out.
func saveErrored(root, scratch string) error {
	from := filepath.Join(root, erroredFile)

	_, err := os.Lstat(from)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	to, err := freePath(filepath.Join(scratch, erroredFile))
	if err == nil {
		err = os.Rename(from, to)
	}

	if err != nil {
		return fmt.Errorf("the state tofu couldn't save can't be moved out of the staged root: %w", err)
	}

	return fmt.Errorf("The state tofu couldn't save is in %s. %s", to, restoreLayer)
}

// freePath is path, or path with the first number after it that gives a name no file has.
func freePath(path string) (string, error) {
	free := path

	for i := 1; ; i++ {
		_, err := os.Lstat(free)
		if errors.Is(err, fs.ErrNotExist) {
			return free, nil
		}

		if err != nil {
			return "", err
		}

		free = fmt.Sprintf("%s.%d", path, i)
	}
}

// pack is state as the module keeps it, gzip then base64.
func pack(state []byte) (string, error) {
	var buf bytes.Buffer

	w := gzip.NewWriter(&buf)
	_, err := w.Write(state)

	err = errors.Join(err, w.Close())
	if err != nil {
		return "", err
	}

	return base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

// unpack is the state in what pack made of it, empty for "".
func unpack(stored string) ([]byte, error) {
	if stored == "" {
		return nil, nil
	}

	r, err := gzip.NewReader(base64.NewDecoder(base64.StdEncoding, strings.NewReader(stored)))
	if err != nil {
		return nil, err
	}

	return io.ReadAll(r)
}

// initAndApply has tofu keep its state in file and runs its init and its apply in the copy's root, the apply only on that backend, then says the last line of the apply.
func initAndApply(ctx context.Context, a *plan.Action, w *seam.Workspace, file string, targets []string) error {
	err := writeOverride(w.Root, file)
	if err != nil {
		return err
	}

	dataDir := filepath.Join(w.Scratch, "data")

	env, err := environment(w, dataDir)
	if err != nil {
		return err
	}

	_, err = run(ctx, a, w.Root, env, "init", "-input=false", "-no-color")
	if err != nil {
		return err
	}

	err = checkBackend(dataDir, file)
	if err != nil {
		return err
	}

	lines, err := run(ctx, a, w.Root, env, "apply", append([]string{"-input=false", "-auto-approve", "-no-color"}, targets...)...)
	if err != nil {
		return err
	}

	for _, line := range slices.Backward(lines) {
		if strings.TrimSpace(line) != "" {
			a.Say(line)

			break
		}
	}

	return nil
}

// environment is what tofu gets of w's environment, and where its own files are, outside the copy. It makes the plugin cache, which tofu wants to be there, and the file that is tofu's CLI configuration in place of the user's.
func environment(w *seam.Workspace, dataDir string) ([]string, error) {
	cache, err := cacheDir()
	if err != nil {
		return nil, err
	}

	plugins := filepath.Join(cache, "virga", "tofu", "plugins")

	err = os.MkdirAll(plugins, 0o700)
	if err != nil {
		return nil, fmt.Errorf("making tofu's plugin cache: %w", err)
	}

	config := filepath.Join(w.Scratch, "virga.tofurc")

	err = os.WriteFile(config, []byte(cliConfig), 0o600)
	if err != nil {
		return nil, fmt.Errorf("writing tofu's CLI configuration: %w", err)
	}

	environ := slices.DeleteFunc(slices.Clone(w.Env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")

		return !slices.Contains(passed, name)
	})

	return append(environ, "TF_CLI_CONFIG_FILE="+config, "TF_DATA_DIR="+dataDir, "TF_PLUGIN_CACHE_DIR="+plugins, "TF_IN_AUTOMATION=1"), nil
}

// cacheDir is the user's cache directory, $XDG_CACHE_HOME or ~/.cache.
func cacheDir() (string, error) {
	cache := os.Getenv("XDG_CACHE_HOME")
	if cache != "" {
		return cache, nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}

	return filepath.Join(home, ".cache"), nil
}

// run runs a subcommand of tofu in dir with env, logs every line it prints, and is the lines of its stdout. Its error has the last lines of stderr.
func run(ctx context.Context, a *plan.Action, dir string, env []string, subcommand string, args ...string) (lines []string, err error) {
	cmd := exec.Command(command, append([]string{subcommand}, args...)...)
	cmd.Dir, cmd.Env = dir, env

	tail := process.NewTail(stderrTail)

	err = process.Run(ctx, cmd, process.Options{
		Stdout: func(line string) {
			a.Log(fmt.Sprintf("tofu %s stdout: %s", subcommand, line))

			lines = append(lines, line)
		},
		Stderr: func(line string) {
			a.Log(fmt.Sprintf("tofu %s stderr: %s", subcommand, line))
			tail.Add(line)
		},
		// tofu alone gets one interrupt, since a second one would end it without saving its state.
		Interrupt: func(cmd *exec.Cmd) error { return cmd.Process.Signal(os.Interrupt) },
		Grace:     interruptGrace,
	})
	if err == nil {
		return lines, nil
	}

	if ctx.Err() != nil {
		err = ctx.Err()
	}

	if len(tail.Lines()) > 0 {
		err = fmt.Errorf("%w. Its stderr ended with: %s", err, strings.Join(tail.Lines(), "\n"))
	}

	return nil, fmt.Errorf("tofu %s: %w", subcommand, err)
}
