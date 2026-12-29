package runtime_test

import (
	"context"
	"errors"
	"maps"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/runtime"
)

// commandEnv is the command that carries out the operation of a test binary TestCommandInterruptedTwice starts again.
const commandEnv = "VIRGA_TEST_COMMAND"

// memberArgs are the arguments of an operation on one member.
type memberArgs struct {
	Member string `arg:"member" help:"the member"`
}

// memberIntent is the intent of an operation on node-3 whose plan is build's.
func memberIntent(build func(p *plan.Plan, c *model.Cluster)) op.Intent {
	return op.New(op.Spec[memberArgs]{Name: "op", Plan: func(p *plan.Plan, c *model.Cluster, _ memberArgs) { build(p, c) }}).With(memberArgs{Member: "node-3"})
}

// served is lab with one node a fake answers for, so that a client configuration of it can be written, and the new TMPDIR that configuration goes in.
func served(t *testing.T) (*module.Target, string) {
	t.Helper()

	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)

	node := fake.NewNode(t)
	cert, key := fake.ClientCertificate(t)

	s := api.Server{}
	s.Auth = "trusted"
	s.Environment.Certificate = node.Certificate()
	node.Handle("/1.0", s)

	target := lab()
	target.Addresses = map[string]string{"node-1": node.Addr()}
	target.ClientCertificate, target.ClientKey, target.Insecure = cert, key, true

	return target, tmp
}

// carryScript writes a script that writes the INCUS_CONF it got to $DIR/conf, then runs body. It is the script's path and DIR, a new directory.
func carryScript(t *testing.T, body string) (string, string) {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, "carry.sh")

	err := os.WriteFile(path, []byte("#!/bin/sh\nDIR='"+dir+"'\nprintf %s \"$INCUS_CONF\" > \"$DIR/conf.new\"\nmv \"$DIR/conf.new\" \"$DIR/conf\"\n"+body), 0o700)
	if err != nil {
		t.Fatalf("writing the script: %v", err)
	}

	return path, dir
}

// gone fails the test unless the script of dir saw a client configuration with a config.yml in tmp, and tmp is empty now.
func gone(t *testing.T, dir, tmp string) {
	t.Helper()

	conf, err := os.ReadFile(filepath.Join(dir, "conf"))
	if err != nil || !strings.HasPrefix(string(conf), tmp+string(filepath.Separator)) {
		t.Fatalf("the script's INCUS_CONF is %q, %v, want a directory in %s", conf, err, tmp)
	}

	left, err := os.ReadDir(tmp)
	if err != nil || len(left) != 0 {
		t.Fatalf("%s has %v, %v after the command, want the client configuration gone", tmp, left, err)
	}
}

// exists is the check that the file at path exists.
func exists(path string) model.Check {
	return func(*model.Cluster) error {
		_, err := os.Stat(path)

		return err
	}
}

// until waits for ok, and fails the test after a minute, which only something that hangs takes.
func until(t *testing.T, what string, ok func() bool) {
	t.Helper()

	deadline := time.Now().Add(time.Minute)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("a minute went by without this: %s", what)
		}

		time.Sleep(10 * time.Millisecond)
	}
}

// appears waits until the file at path exists.
func appears(t *testing.T, path string) {
	t.Helper()

	until(t, path+" exists", func() bool { return exists(path)(nil) == nil })
}

// runLog is what the run's log holds.
func runLog(t *testing.T, r *runtime.Run) string {
	t.Helper()

	log, err := os.ReadFile(filepath.Join(r.Dir, "log"))
	if err != nil {
		t.Fatalf("reading the run's log: %v", err)
	}

	return string(log)
}

func TestCommandCarriesItOut(t *testing.T) {
	target, tmp := served(t)
	t.Setenv("INCUS_REMOTE", "prod")

	script, dir := carryScript(t, `cp -R "$INCUS_CONF" "$DIR/incus"
cat > "$DIR/args"
echo '{"message":"working"}'
echo 'not json'
env | grep -E '^(INCUS|VIRGA)_' > "$DIR/env"
touch "$DIR/done"
`)

	w := newWorld()
	intent := memberIntent(func(p *plan.Plan, _ *model.Cluster) {
		p.Gate("g", fails("it was evaluated"))
		p.Step(plan.Step{Name: "a", Do: w.set("a")})
		p.Post("ran", exists(filepath.Join(dir, "done")))
	})

	out, r, err := operateIn(t, "", target, w, runtime.Request{Name: "x.y", Intent: intent, By: runtime.Command{Path: script}})

	want := []string{"command " + script + ": working", "command " + script + ": done", "wait postconditions: done", "post ran: ok", "operation x.y: done"}
	if err != nil || !slices.Equal(lines(out), want) || w.has("a") {
		t.Fatalf("Operate() = %v with the output %q and the step a run %t, want nil, %q and no step", err, lines(out), w.has("a"), want)
	}

	if !strings.Contains(runLog(t, r), "not json") {
		t.Fatalf("the run's log is\n%s\nwant the line not json in it", runLog(t, r))
	}

	args, err := os.ReadFile(filepath.Join(dir, "args"))
	if err != nil || string(args) != string(intent.JSON())+"\n" {
		t.Fatalf("the command's stdin is %q, %v, want %s", args, err, intent.JSON())
	}

	conf, _ := os.ReadFile(filepath.Join(dir, "conf"))
	environ, _ := os.ReadFile(filepath.Join(dir, "env"))
	got := strings.Split(string(environ), "\n")

	for _, kv := range []string{"VIRGA_OPERATION=x.y", "VIRGA_TARGET=virtual", "INCUS_CONF=" + string(conf), "INCUS_GLOBAL_CONF=" + filepath.Join(string(conf), "global")} {
		if !slices.Contains(got, kv) {
			t.Fatalf("the command's environment is\n%s\nwant %s in it", environ, kv)
		}
	}

	if slices.ContainsFunc(got, func(kv string) bool { return strings.HasPrefix(kv, "INCUS_REMOTE=") }) {
		t.Fatalf("the command's environment is\n%s\nwant no INCUS_REMOTE in it", environ)
	}

	// A plain incus in the script reaches the cluster under test.
	client := loadClientConfig(t, filepath.Join(dir, "incus"))
	if client.DefaultRemote != "lab" || !slices.Equal(slices.Sorted(maps.Keys(client.Remotes)), []string{"images", "lab", "local"}) ||
		!slices.Equal(client.Remotes["lab"].Addrs, []string{"https://" + target.Addresses["node-1"]}) {
		t.Fatalf("the command's configuration is %+v, want lab at its node alone as its default, beside images and the static local", client)
	}

	gone(t, dir, tmp)

	records, err := r.Records().List()
	if err != nil || len(records) != 0 {
		t.Fatalf("the records are %+v, %v, want none", records, err)
	}
}

func TestCommandRefuses(t *testing.T) {
	target, tmp := served(t)
	script, dir := carryScript(t, "echo 'a first line' >&2\necho 'member answers' >&2\nexit 2\n")

	out, _, err := operate(t, target, newWorld(), runtime.Request{By: runtime.Command{Path: script}}, func(p *plan.Plan, _ *model.Cluster) {
		p.Post("p", fails("never checked"))
	})
	if !errors.Is(err, runtime.ErrRefused) || !strings.Contains(err.Error(), "the command "+script+" refused: member answers") {
		t.Fatalf("Operate() = %v, want ErrRefused with the command's refusal and its stderr's last line", err)
	}

	want := []string{"command " + script + ": refused, member answers"}
	if !slices.Equal(lines(out), want) {
		t.Fatalf("the output is %q, want %q", lines(out), want)
	}

	gone(t, dir, tmp)
}

func TestCommandRefusesWithABlankLastLine(t *testing.T) {
	for stderr, reason := range map[string]string{
		`the disk is full\n\n  \n`: "the disk is full",
		`  the disk is full \t\n`:  "the disk is full",
		`\n  \n`:                   "it gave no reason on stderr",
	} {
		t.Run(stderr, func(t *testing.T) {
			target, _ := served(t)
			script, _ := carryScript(t, "printf '"+stderr+"' >&2\nexit 2\n")

			out, _, err := operate(t, target, newWorld(), runtime.Request{By: runtime.Command{Path: script}}, func(*plan.Plan, *model.Cluster) {})

			want := []string{"command " + script + ": refused, " + reason}
			if !errors.Is(err, runtime.ErrRefused) || !slices.Equal(lines(out), want) {
				t.Fatalf("Operate() = %v with the output %q, want ErrRefused and %q", err, lines(out), want)
			}
		})
	}
}

func TestARefusalWhoseConfigurationStaysIsAFailure(t *testing.T) {
	runtime.SetRemoveAll(t, func(string) error { return errors.New("it is busy") })

	target, _ := served(t)
	script, dir := carryScript(t, "echo 'member answers' >&2\nexit 2\n")

	out, _, err := operate(t, target, newWorld(), runtime.Request{By: runtime.Command{Path: script}}, func(*plan.Plan, *model.Cluster) {})

	conf, readErr := os.ReadFile(filepath.Join(dir, "conf"))
	if readErr != nil {
		t.Fatalf("reading the script's INCUS_CONF: %v", readErr)
	}

	refusal := "the command " + script + " refused: member answers"
	left := string(conf) + ", which holds the client key of lab, couldn't be deleted. Delete it yourself: it is busy"

	if err == nil || errors.Is(err, runtime.ErrRefused) || err.Error() != refusal+"\n"+left {
		t.Fatalf("Operate() = %v, want a failure that is no refusal and says %q and %q", err, refusal, left)
	}

	want := []string{"command " + script + ": refused, member answers"}
	if !slices.Equal(lines(out), want) {
		t.Fatalf("the output is %q, want %q", lines(out), want)
	}
}

func TestCommandOnATargetNamedLocalIsRefused(t *testing.T) {
	target, tmp := served(t)
	target.Name = "local"
	script, dir := carryScript(t, "touch \"$DIR/ran\"\n")

	out, _, err := operate(t, target, newWorld(), runtime.Request{By: runtime.Command{Path: script}}, func(p *plan.Plan, _ *model.Cluster) {
		p.Post("p", fails("never checked"))
	})
	if !errors.Is(err, runtime.ErrRefused) {
		t.Fatalf("Operate() = %v, want ErrRefused", err)
	}

	got := lines(out)
	if len(got) != 1 || !strings.HasPrefix(got[0], "command "+script+": refused, ") {
		t.Fatalf("the output is %q, want the command refused", got)
	}

	left, globErr := filepath.Glob(filepath.Join(tmp, "virga-incus-*"))
	if exists(filepath.Join(dir, "ran"))(nil) == nil || globErr != nil || len(left) != 0 {
		t.Fatalf("the script ran or %v is left, want neither", left)
	}
}

func TestCommandFails(t *testing.T) {
	target, tmp := served(t)
	script, dir := carryScript(t, `i=1
while [ "$i" -le 25 ]; do echo "line $i" >&2; i=$((i + 1)); done
exit 3
`)

	_, r, err := operate(t, target, newWorld(), runtime.Request{By: runtime.Command{Path: script}}, func(p *plan.Plan, _ *model.Cluster) {
		p.Post("p", fails("never checked"))
	})
	if err == nil || errors.Is(err, runtime.ErrRefused) || !strings.Contains(err.Error(), "command "+script+": exit status 3") ||
		!strings.Contains(err.Error(), "line 25") || !strings.Contains(err.Error(), "line 6") || strings.Contains(err.Error(), "line 5") {
		t.Fatalf("Operate() = %v, want a failure with exit status 3 and stderr's last 20 lines, line 6 to line 25", err)
	}

	if !strings.Contains(runLog(t, r), "line 1\n") {
		t.Fatalf("the run's log is\n%s\nwant all of stderr in it", runLog(t, r))
	}

	gone(t, dir, tmp)
}

func TestCommandInterrupted(t *testing.T) {
	target, tmp := served(t)
	script, dir := carryScript(t, "sleep 30\n")

	r, _ := start(t, runtime.Options{Target: target, Modules: []module.Module{worldModule{w: newWorld()}}})
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)

	go func() {
		ended <- r.Operate(ctx, runtime.Request{Name: "test.op", Intent: intent(func(*plan.Plan, *model.Cluster) {}), By: runtime.Command{Path: script}})
	}()

	// The script runs once it wrote its INCUS_CONF.
	appears(t, filepath.Join(dir, "conf"))
	cancel()

	select {
	case err := <-ended:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Operate() = %v, want the context's error", err)
		}

	// Half of commandGrace, after which the command is killed.
	case <-time.After(5 * time.Second):
		t.Fatal("Operate() goes on 5s after its context ended")
	}

	gone(t, dir, tmp)
}

// childOf is the process whose id the script of dir wrote to $DIR/child. It is killed with the test when it still runs.
func childOf(t *testing.T, dir string) int {
	t.Helper()

	written, err := os.ReadFile(filepath.Join(dir, "child"))
	if err != nil {
		t.Fatalf("reading the child's id: %v", err)
	}

	pid, err := strconv.Atoi(strings.TrimSpace(string(written)))
	if err != nil {
		t.Fatalf("the child's id: %v", err)
	}

	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })

	return pid
}

// ends fails the test unless process pid ends within 5 seconds.
func ends(t *testing.T, pid int) {
	t.Helper()

	for deadline := time.Now().Add(5 * time.Second); fake.Runs(pid); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the child still runs after 5s")
		}
	}
}

// leavesAChild is a script's body that leaves a child holding its stdout and exits with 0.
const leavesAChild = "sleep 60 &\necho $! > \"$DIR/child\"\n"

func TestCommandThatLeavesAChildIsDone(t *testing.T) {
	target, tmp := served(t)
	script, dir := carryScript(t, leavesAChild)

	began := time.Now()
	out, _, err := operate(t, target, newWorld(), runtime.Request{By: runtime.Command{Path: script}}, func(p *plan.Plan, _ *model.Cluster) {
		p.Post("ran", exists(filepath.Join(dir, "child")))
	})
	took := time.Since(began)
	child := childOf(t, dir)

	want := []string{"command " + script + ": done", "wait postconditions: done", "post ran: ok", "operation test.op: done"}
	if err != nil || !slices.Equal(lines(out), want) || took > 5*time.Second {
		t.Fatalf("Operate() = %v after %s with the output %q, want nil within 5s and %q", err, took, lines(out), want)
	}

	if !fake.Runs(child) {
		t.Fatal("the child ended with a run that nothing interrupted, want it left running")
	}

	gone(t, dir, tmp)
}

func TestChildOutlivesARunThatEnded(t *testing.T) {
	for _, exit := range []string{"0", "1"} {
		t.Run("exit "+exit, func(t *testing.T) {
			target, _ := served(t)
			script, dir := carryScript(t, leavesAChild+"exit "+exit+"\n")

			r, _ := start(t, runtime.Options{Target: target, Modules: []module.Module{worldModule{w: newWorld()}}})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			err := r.Operate(ctx, runtime.Request{Name: "test.op", By: runtime.Command{Path: script}, Intent: intent(func(p *plan.Plan, _ *model.Cluster) {
				p.Post("p", holds)
			})})
			if (err == nil) != (exit == "0") {
				t.Fatalf("Operate() = %v for exit %s", err, exit)
			}

			child := childOf(t, dir)
			cancel()

			// A watch that outlived the run would end the child at once.
			time.Sleep(200 * time.Millisecond)

			if !fake.Runs(child) {
				t.Fatal("the child ended with a context that ended after the run, want it left running")
			}
		})
	}
}

// writer is a function as an io.Writer.
type writer func(p []byte)

func (w writer) Write(p []byte) (int, error) {
	w(p)

	return len(p), nil
}

func TestInterruptAsACommandExits(t *testing.T) {
	for _, exit := range []string{"0", "1"} {
		t.Run("exit "+exit, func(t *testing.T) {
			target, tmp := served(t)
			script, dir := carryScript(t, leavesAChild+"echo '{\"message\":\"leaving\"}'\nexit "+exit+"\n")

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			// The script has exited by the time ctx ends, and the run hasn't seen its last line through.
			out := writer(func(p []byte) {
				if strings.Contains(string(p), "leaving") {
					time.Sleep(200 * time.Millisecond)
					cancel()
				}
			})

			r, _ := start(t, runtime.Options{Out: out, Target: target, Modules: []module.Module{worldModule{w: newWorld()}}})

			err := r.Operate(ctx, runtime.Request{Name: "test.op", By: runtime.Command{Path: script}, Intent: intent(func(p *plan.Plan, _ *model.Cluster) {
				p.Post("p", fails("it never holds"))
			})})
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("Operate() = %v, want the context's error", err)
			}

			ends(t, childOf(t, dir))
			gone(t, dir, tmp)
		})
	}
}

func TestInterruptSignalsAChildOnce(t *testing.T) {
	target, tmp := served(t)

	// The script ends at its SIGTERM, and its child notes each one and goes on. The child forks nothing, since a signal that comes as dash forks can end it in spite of its trap.
	script, dir := carryScript(t, `(
	trap 'echo TERM >> "$DIR/signals"' TERM
	: > "$DIR/trapped"
	while [ -d "$DIR" ] && [ ! -e "$DIR/release" ]; do :; done
) &
echo $! > "$DIR/child"
while [ ! -e "$DIR/trapped" ]; do sleep 0.01; done
touch "$DIR/ready"
wait
`)

	// The child notes the first signal while the run prints that the command failed, so a second isn't merged into it.
	out := writer(func(p []byte) {
		if strings.Contains(string(p), "failed") {
			time.Sleep(100 * time.Millisecond)
		}
	})

	r, _ := start(t, runtime.Options{Out: out, Target: target, Modules: []module.Module{worldModule{w: newWorld()}}})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	ended := make(chan error, 1)

	go func() {
		ended <- r.Operate(ctx, runtime.Request{Name: "test.op", Intent: intent(func(*plan.Plan, *model.Cluster) {}), By: runtime.Command{Path: script}})
	}()

	appears(t, filepath.Join(dir, "ready"))

	child := childOf(t, dir)
	cancel()

	err := <-ended
	if !errors.Is(err, context.Canceled) || !fake.Runs(child) {
		t.Fatalf("Operate() = %v with the child running %t, want the context's error and true", err, fake.Runs(child))
	}

	err = os.WriteFile(filepath.Join(dir, "release"), nil, 0o600)
	if err != nil {
		t.Fatalf("releasing the child: %v", err)
	}

	ends(t, child)

	signals, err := os.ReadFile(filepath.Join(dir, "signals"))
	if err != nil || string(signals) != "TERM\n" {
		t.Fatalf("the child got the signals %q, %v, want one TERM", signals, err)
	}

	gone(t, dir, tmp)
}

func TestInterruptEndsWhatACommandLeft(t *testing.T) {
	target, tmp := served(t)
	script, dir := carryScript(t, leavesAChild)

	r, _ := start(t, runtime.Options{Target: target, Modules: []module.Module{worldModule{w: newWorld()}}})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	ended := make(chan error, 1)

	go func() {
		ended <- r.Operate(ctx, runtime.Request{Name: "test.op", By: runtime.Command{Path: script}, Intent: intent(func(p *plan.Plan, _ *model.Cluster) {
			p.Post("p", fails("it never holds"))
		})})
	}()

	until(t, "the command ended", func() bool {
		log := runLog(t, r)

		return strings.Contains(log, "command "+script+": done") || strings.Contains(log, "command "+script+": failed")
	})

	child := childOf(t, dir)
	cancel()

	ends(t, child)

	err := <-ended
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Operate() = %v, want the context's error", err)
	}

	gone(t, dir, tmp)
}

func TestCommandThatIgnoresSIGTERMIsKilled(t *testing.T) {
	runtime.SetCommandGrace(t, 200*time.Millisecond)

	target, tmp := served(t)
	script, dir := carryScript(t, "trap '' TERM\necho $$ > \"$DIR/child\"\ntouch \"$DIR/ready\"\nwhile [ -d \"$DIR\" ]; do sleep 0.05; done\n")

	r, _ := start(t, runtime.Options{Target: target, Modules: []module.Module{worldModule{w: newWorld()}}})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	ended := make(chan error, 1)

	go func() {
		ended <- r.Operate(ctx, runtime.Request{Name: "test.op", Intent: intent(func(*plan.Plan, *model.Cluster) {}), By: runtime.Command{Path: script}})
	}()

	appears(t, filepath.Join(dir, "ready"))

	command := childOf(t, dir)
	cancel()

	select {
	case err := <-ended:
		if !errors.Is(err, context.Canceled) || fake.Runs(command) {
			t.Fatalf("Operate() = %v with the command running %t, want the context's error and false", err, fake.Runs(command))
		}

	case <-time.After(5 * time.Second):
		t.Fatal("Operate() goes on 5s after its context ended")
	}

	gone(t, dir, tmp)
}

func TestCommandInterruptedTwice(t *testing.T) {
	command := os.Getenv(commandEnv)
	if command != "" {
		interruptedTwice(t, command)

		return
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("Executable: %v", err)
	}

	// The command ignores its SIGTERM and runs until interruptedTwice releases it, or its directory is gone.
	script, dir := carryScript(t, "trap '' TERM\ntouch \"$DIR/ready\"\nwhile [ -d \"$DIR\" ] && [ ! -e \"$DIR/release\" ]; do sleep 0.01; done\n")
	tmp := t.TempDir()

	// A signal no one holds kills the process it's sent to, so the operation gets one of its own.
	child := exec.CommandContext(t.Context(), exe, "-test.run=^TestCommandInterruptedTwice$")
	child.Env = append(os.Environ(), commandEnv+"="+script, "TMPDIR="+tmp)

	out, err := child.CombinedOutput()
	if err != nil {
		t.Errorf("the interrupted process ended with %v, want it to end by itself:\n%s", err, out)
	}

	gone(t, dir, tmp)
}

// interruptedTwice carries an operation out by command, and interrupts this process once the command is ready and again once the run holds interrupts, which have their default effect back by then, as in virga.Run.
func interruptedTwice(t *testing.T, command string) {
	t.Helper()

	ctx, stop := signal.NotifyContext(t.Context(), runtime.Interrupts()...)
	defer stop()

	// The configuration goes in the directory the test that started this process looks at.
	tmp := os.Getenv("TMPDIR")
	target, _ := served(t)
	t.Setenv("TMPDIR", tmp)

	r, _ := start(t, runtime.Options{Target: target, Modules: []module.Module{worldModule{w: newWorld()}}})
	ended := make(chan error, 1)

	go func() {
		ended <- r.Operate(ctx, runtime.Request{Name: "test.op", Intent: intent(func(*plan.Plan, *model.Cluster) {}), By: runtime.Command{Path: command}})
	}()

	dir := filepath.Dir(command)
	appears(t, filepath.Join(dir, "ready"))
	interrupt(t, syscall.SIGINT)
	<-ctx.Done()
	stop()

	until(t, "the run holds interrupts", func() bool { return strings.Contains(runLog(t, r), "interrupts are held") })
	interrupt(t, syscall.SIGINT)

	// The kernel can hand the second over late, when the run is done and holds none.
	late := make(chan os.Signal, 1)
	signal.Notify(late, os.Interrupt)

	defer signal.Stop(late)

	err := os.WriteFile(filepath.Join(dir, "release"), nil, 0o600)
	if err != nil {
		t.Fatalf("releasing the command: %v", err)
	}

	err = <-ended
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Operate() = %v, want the context's error", err)
	}
}

// interrupt sends this process the signal s, and returns once a signal sent after it has come.
func interrupt(t *testing.T, s syscall.Signal) {
	t.Helper()

	after := make(chan os.Signal, 1)
	signal.Notify(after, syscall.SIGUSR1)

	defer signal.Stop(after)

	for _, each := range []syscall.Signal{s, syscall.SIGUSR1} {
		err := syscall.Kill(os.Getpid(), each)
		if err != nil {
			t.Fatalf("sending %s: %v", each, err)
		}
	}

	<-after
}

func TestCommandOfASpec(t *testing.T) {
	target, tmp := served(t)
	script, dir := carryScript(t, "touch \"$DIR/done\"\n")

	// A command of the same name on PATH that fails.
	other, _ := carryScript(t, "exit 3\n")
	t.Setenv("PATH", filepath.Dir(other)+string(filepath.ListSeparator)+os.Getenv("PATH"))
	t.Chdir(filepath.Dir(script))

	carry := op.New(op.Spec[struct{}]{Name: "op", Command: filepath.Base(script), Posts: func(struct{}) []model.NamedCheck {
		return []model.NamedCheck{{Name: "ran", Check: exists(filepath.Join(dir, "done"))}}
	}})

	out, _, err := operateIn(t, "", target, newWorld(), runtime.Request{Intent: carry.With(struct{}{})})

	want := []string{"command carry.sh: done", "wait postconditions: done", "post ran: ok", "operation test.op: done"}
	if err != nil || !slices.Equal(lines(out), want) {
		t.Fatalf("Operate() = %v with the output %q, want nil and %q", err, lines(out), want)
	}

	gone(t, dir, tmp)
}

func TestCommandRunsFromTheRunsDirectory(t *testing.T) {
	target, tmp := served(t)
	script, dir := carryScript(t, "pwd > \"$DIR/pwd\"\n")

	for _, path := range []string{script, filepath.Base(script)} {
		carry := op.New(op.Spec[struct{}]{Name: "op", Command: path, Posts: func(struct{}) []model.NamedCheck {
			return []model.NamedCheck{{Name: "p", Check: holds}}
		}})
		r, out := start(t, runtime.Options{Dir: dir, Target: target, Modules: []module.Module{worldModule{w: newWorld()}}})

		err := r.Operate(t.Context(), runtime.Request{Name: "test.op", Intent: carry.With(struct{}{})})

		want := []string{"command " + path + ": done", "wait postconditions: done", "post p: ok", "operation test.op: done"}
		if err != nil || !slices.Equal(lines(out), want) {
			t.Fatalf("Operate() = %v with the output %q, want nil and %q", err, lines(out), want)
		}
	}

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	ran, err := os.ReadFile(filepath.Join(dir, "pwd"))
	if err != nil || string(ran) != cwd+"\n" {
		t.Fatalf("the script ran in %q, %v, want %s", ran, err, cwd)
	}

	gone(t, dir, tmp)
}

func TestCarriedDryRun(t *testing.T) {
	remote, fingerprint, _ := home(t)
	script, dir := carryScript(t, "touch \"$DIR/ran\"\n")

	build := func(p *plan.Plan, _ *model.Cluster) {
		p.Gate("g", fails("it was evaluated"))
		p.Note("node-3 goes with its volumes")
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error { return nil }})
		p.Post("p", holds)
	}

	listed := []string{"note node-3 goes with its volumes", "command " + script + ": to do", "post p: to check"}

	out, r, err := operate(t, lab(), newWorld(), runtime.Request{DryRun: true, By: runtime.Command{Path: script}}, build)

	want := slices.Concat([]string{"plan test.op on lab: 0 nodes"}, listed)
	if err != nil || !slices.Equal(lines(out), want) {
		t.Fatalf("Operate() of a dry run = %v with the output %q, want nil and %q", err, lines(out), want)
	}

	records, err := r.Records().List()
	if err != nil || len(records) != 0 {
		t.Fatalf("the records are %+v, %v, want none", records, err)
	}

	// A real cluster lists it too, before the confirmation.
	out, _, err = operate(t, remote(), newWorld(), runtime.Request{By: runtime.Command{Path: script}}, build)
	if !errors.Is(err, runtime.ErrRefused) || !strings.Contains(err.Error(), "--yes") || len(lines(out)) != 4 ||
		!strings.HasPrefix(lines(out)[0], "plan test.op on home: ") || !strings.HasSuffix(lines(out)[0], fingerprint+", 3 members") || !slices.Equal(lines(out)[1:], listed) {
		t.Fatalf("Operate() on a real cluster without a terminal = %v with the output %q, want it refused for --yes after the header and %q", err, lines(out), listed)
	}

	_, err = os.Stat(filepath.Join(dir, "ran"))
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the script ran: %v", err)
	}
}

func TestCarriedResumeIsRefused(t *testing.T) {
	w := newWorld()

	_, _, err := operate(t, lab(), w, runtime.Request{Resume: "20261221-101530-00000000", By: runtime.Command{Path: "./remove.sh"}}, func(*plan.Plan, *model.Cluster) {})
	if !errors.Is(err, runtime.ErrRefused) || !strings.Contains(err.Error(), "test.op is carried out by command ./remove.sh, which keeps no record to resume") || w.observed() != 0 {
		t.Fatalf("Operate() of a resume by a command = %v after %d observations, want it refused before any", err, w.observed())
	}
}

// pauser is a Pauser whose user.virga.continue is a map's.
type pauser struct {
	mu   sync.Mutex
	keys map[string]string
}

func (p *pauser) set(value string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.keys["user.virga.continue"] = value
}

func (p *pauser) value() string {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.keys["user.virga.continue"]
}

func (p *pauser) Pause() error {
	p.set("waiting")

	return nil
}

func (p *pauser) Continued() (bool, error) {
	return p.value() == "continued", nil
}

func (p *pauser) Unpause() error {
	p.set("")

	return nil
}

func TestByHand(t *testing.T) {
	runtime.SetPauseInterval(t, 10*time.Millisecond)

	// A continue left from an earlier pause.
	env := &pauser{keys: map[string]string{"user.virga.continue": "continued"}}

	r, out := start(t, runtime.Options{Target: lab(), Modules: []module.Module{worldModule{w: newWorld()}}})
	q := runtime.Request{Name: "test.op", By: runtime.ByHand{Env: env}, Intent: intent(func(p *plan.Plan, _ *model.Cluster) {
		p.Gate("g", fails("it was evaluated"))
		p.Step(plan.Step{Name: "a", Say: "do a", Do: func(context.Context, *plan.Action) error { return nil }})
		p.Step(plan.Step{Name: "b", Say: "do b", Do: func(context.Context, *plan.Action) error { return nil }})
		p.Wait(plan.Wait{Name: "w", Check: holds, Deadline: time.Minute})
		p.Post("p", holds)
	})}

	waiting := func(ctx context.Context) <-chan error {
		ended := make(chan error, 1)
		go func() { ended <- r.Operate(ctx, q) }()

		select {
		case err := <-ended:
			t.Fatalf("Operate() = %v before anyone continued, want it to wait", err)
		case <-time.After(100 * time.Millisecond):
		}

		if env.value() != "waiting" {
			t.Fatalf("user.virga.continue is %q while the test waits, want waiting", env.value())
		}

		return ended
	}

	ended := waiting(t.Context())
	env.set("continued")

	err := <-ended
	if err != nil || env.value() != "" {
		t.Fatalf("Operate() = %v with user.virga.continue %q once continued, want nil and none", err, env.value())
	}

	want := []string{
		"check first: g",
		"1. do a",
		"2. do b",
		"3. wait until w, within 1m0s",
		"then Virga checks: p",
		"waiting for virga env continue lab. virga env shell lab opens a shell on its cluster",
		"by hand: done",
		"wait postconditions: done",
		"post p: ok",
		"operation test.op: done",
	}

	if !slices.Equal(lines(out), want) {
		t.Fatalf("the output is %q, want %q", lines(out), want)
	}

	ctx, cancel := context.WithCancel(t.Context())
	ended = waiting(ctx)
	cancel()

	err = <-ended
	if !errors.Is(err, context.Canceled) || env.value() != "" {
		t.Fatalf("Operate() = %v with user.virga.continue %q once its context ended, want the context's error and none", err, env.value())
	}
}

// unreadable is a pauser whose Continued fails failures times, then says true.
type unreadable struct {
	pauser

	failures int
}

func (u *unreadable) Continued() (bool, error) {
	if u.failures > 0 {
		u.failures--

		return false, errors.New("connection refused")
	}

	return true, nil
}

// unread is the line of a failed read of unreadable's Continued.
const unread = "reading whether virga env continue ran: connection refused. Trying again"

func TestByHandGoesOnAfterAFailedRead(t *testing.T) {
	runtime.SetPauseInterval(t, 10*time.Millisecond)

	env := &unreadable{pauser: pauser{keys: map[string]string{}}, failures: 2}

	out, _, err := operate(t, lab(), newWorld(), runtime.Request{By: runtime.ByHand{Env: env}}, func(p *plan.Plan, _ *model.Cluster) {
		p.Post("p", holds)
	})

	got := lines(out)
	printed := len(slices.DeleteFunc(slices.Clone(got), func(line string) bool { return line != unread }))

	if err != nil || env.failures != 0 || printed != 1 || !slices.Contains(got, "operation test.op: done") {
		t.Fatalf("Operate() = %v with the output %q, want it done with %q once", err, got, unread)
	}
}

func TestByHandEndsWithItsContext(t *testing.T) {
	runtime.SetPauseInterval(t, 10*time.Millisecond)

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	// The context ends once a read has failed.
	out := writer(func(p []byte) {
		if strings.Contains(string(p), unread) {
			cancel()
		}
	})

	env := &unreadable{pauser: pauser{keys: map[string]string{}}, failures: math.MaxInt}
	r, _ := start(t, runtime.Options{Out: out, Target: lab(), Modules: []module.Module{worldModule{w: newWorld()}}})

	err := r.Operate(ctx, runtime.Request{Name: "test.op", By: runtime.ByHand{Env: env}, Intent: intent(func(*plan.Plan, *model.Cluster) {})})
	if !errors.Is(err, context.Canceled) || env.value() != "" {
		t.Fatalf("Operate() = %v with user.virga.continue %q, want the context's error and none", err, env.value())
	}
}

func TestCarriedWithoutAPostconditionIsNotDone(t *testing.T) {
	runtime.SetPauseInterval(t, 10*time.Millisecond)

	target, _ := served(t)
	script, _ := carryScript(t, "")

	for name, by := range map[string]runtime.Carrier{
		"by a command": runtime.Command{Path: script},
		"by hand":      runtime.ByHand{Env: &unreadable{pauser: pauser{keys: map[string]string{}}}},
	} {
		t.Run(name, func(t *testing.T) {
			r, out := start(t, runtime.Options{Target: target, Modules: []module.Module{worldModule{w: newWorld()}}})

			err := r.Operate(t.Context(), runtime.Request{Name: "member.set-role", By: by, Intent: intent(func(*plan.Plan, *model.Cluster) {})})

			want := "member.set-role: its plan has no postcondition, so Virga checked nothing and can't tell whether it is done"
			if err == nil || errors.Is(err, runtime.ErrRefused) || err.Error() != want {
				t.Fatalf("Operate() = %v, want a failure that says %q", err, want)
			}

			if strings.Contains(out.String(), "operation ") {
				t.Fatalf("the output is %q, want no line of the operation", lines(out))
			}
		})
	}
}

func TestCarriedRunsTheStepsThatKeep(t *testing.T) {
	runtime.SetPauseInterval(t, 10*time.Millisecond)

	target, _ := served(t)
	script, dir := carryScript(t, "test -f \"$DIR/noted\"\n")
	noted := filepath.Join(dir, "noted")

	build := func(p *plan.Plan, _ *model.Cluster) {
		if !p.Carried() {
			t.Error("Carried() = false in a run by a command")
		}

		never := func(context.Context, *plan.Action) error {
			t.Error("a step that keeps nothing ran")

			return nil
		}

		p.Step(plan.Step{Name: "a", Say: "do a", Do: never})
		p.Step(plan.Step{Name: "note", Say: "keep a fact", Keeps: true, Do: func(context.Context, *plan.Action) error {
			return os.WriteFile(noted, nil, 0o600)
		}})
		p.Wait(plan.Wait{Name: "w", Check: fails("it was waited for"), Deadline: time.Minute})
		p.Post("p", holds)
	}

	out, _, err := operate(t, target, newWorld(), runtime.Request{DryRun: true, By: runtime.Command{Path: script}}, build)

	listed := []string{"step note: to do", "command " + script + ": to do", "post p: to check"}
	if err != nil || !slices.Equal(lines(out)[1:], listed) {
		t.Fatalf("Operate() of a dry run = %v with the output %q, want nil and %q after the header", err, lines(out), listed)
	}

	_, err = os.Stat(noted)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a dry run ran the step that keeps: %v", err)
	}

	out, _, err = operate(t, target, newWorld(), runtime.Request{By: runtime.Command{Path: script}}, build)
	if err != nil || !slices.Contains(lines(out), "step note: done") {
		t.Fatalf("Operate() by a command = %v with the output %q, want the step done before the script ran", err, lines(out))
	}

	err = os.Remove(noted)
	if err != nil {
		t.Fatalf("removing %s: %v", noted, err)
	}

	env := &unreadable{pauser: pauser{keys: map[string]string{}}}

	out, _, err = operate(t, target, newWorld(), runtime.Request{By: runtime.ByHand{Env: env}}, build)

	want := []string{
		"step note: done",
		"1. do a",
		"2. wait until w, within 1m0s",
		"then Virga checks: p",
	}

	if err != nil || len(lines(out)) < len(want) || !slices.Equal(lines(out)[:len(want)], want) {
		t.Fatalf("Operate() by hand = %v with the output %q, want nil and it to begin with %q", err, lines(out), want)
	}

	_, err = os.Stat(noted)
	if err != nil {
		t.Fatalf("the step that keeps didn't run by hand: %v", err)
	}
}

func TestCarriedStopsAtAStepThatCannotKeep(t *testing.T) {
	target, _ := served(t)
	script, dir := carryScript(t, "touch \"$DIR/ran\"\n")

	for name, c := range map[string]struct {
		do   func(cancel context.CancelFunc) error
		want string
	}{
		"it fails":            {func(context.CancelFunc) error { return errors.New("boom") }, "step note: boom"},
		"the run ends in it":  {func(cancel context.CancelFunc) error { cancel(); return context.Canceled }, "step note: context canceled"},
		"the run ends by now": {func(cancel context.CancelFunc) error { cancel(); return nil }, "context canceled"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			r, out := start(t, runtime.Options{Target: target, Modules: []module.Module{worldModule{w: newWorld()}}})

			err := r.Operate(ctx, runtime.Request{Name: "test.op", By: runtime.Command{Path: script}, Intent: intent(func(p *plan.Plan, _ *model.Cluster) {
				p.Step(plan.Step{Name: "note", Keeps: true, Do: func(context.Context, *plan.Action) error { return c.do(cancel) }})
				p.Post("p", holds)
			})})
			if err == nil || err.Error() != c.want {
				t.Fatalf("Operate() = %v, want %q", err, c.want)
			}

			_, err = os.Stat(filepath.Join(dir, "ran"))
			if !errors.Is(err, os.ErrNotExist) || strings.Contains(out.String(), "command ") {
				t.Fatalf("the command started: %v, with the output %q", err, lines(out))
			}
		})
	}
}
