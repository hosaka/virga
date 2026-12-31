package start_test

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/internal/start"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/topology"
)

// runEnv is set for the test binary that a test starts again to run its command line.
const runEnv = "VIRGA_TEST_START"

func TestMain(m *testing.M) {
	if os.Getenv(runEnv) != "" {
		start.Run(cli.Config{Modules: []module.Module{waits{}}, Topology: &topology.Topology{Name: "home"}})
	}

	m.Run()
}

// waits has the local commands that a test interrupts.
type waits struct{}

func (waits) Name() string { return "waits" }

func (waits) Reads() []string { return nil }

func (waits) Locals() []op.Local {
	return []op.Local{
		{Name: "ends", Summary: "Wait for a signal", Description: "It ends at a signal.", Run: ends},
		{Name: "stays", Summary: "Wait for a second signal", Description: "It goes on after a signal.", Run: stays},
	}
}

func ends(ctx context.Context, in op.LocalInput, _ map[string][]string) error {
	_, _ = fmt.Fprintln(in.Out, "waiting")

	<-ctx.Done()

	return ctx.Err()
}

func stays(ctx context.Context, in op.LocalInput, args map[string][]string) error {
	_ = ends(ctx, in, args)

	time.Sleep(time.Minute)

	return nil
}

// command is the test binary that runs args through start.Run, killed when the test ends.
func command(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.CommandContext(t.Context(), exe, args...)
	cmd.Env = append(os.Environ(), runEnv+"=1", "XDG_STATE_HOME="+t.TempDir())

	return cmd
}

func TestRunExitsWithTheCommandsCode(t *testing.T) {
	for arg, want := range map[string]int{"--version": 0, "nope": 2} {
		cmd := command(t, arg)

		out, err := cmd.CombinedOutput()
		if cmd.ProcessState.ExitCode() != want {
			t.Errorf("%s ended with %v and %q, want the exit code %d", arg, err, out, want)
		}
	}
}

// waiting starts the command name of waits and is its process once it waits, with what it prints on stderr.
func waiting(t *testing.T, name string) (*exec.Cmd, *bytes.Buffer) {
	t.Helper()

	// A process starts with the default effect of a signal its parent takes, so nohup around the tests changes nothing.
	taken := make(chan os.Signal, 1)
	signal.Notify(taken, os.Interrupt, syscall.SIGHUP)

	defer signal.Stop(taken)

	cmd := command(t, "waits", name)

	var stderr bytes.Buffer

	cmd.Stderr = &stderr

	stdout, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}

	if err != nil {
		t.Fatal(err)
	}

	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("waits %s printed %q, %v, want that it waits", name, line, err)
	}

	return cmd, &stderr
}

func TestASignalCancelsTheCommand(t *testing.T) {
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP} {
		cmd, stderr := waiting(t, "ends")

		err := cmd.Process.Signal(sig)
		if err != nil {
			t.Fatal(err)
		}

		err = cmd.Wait()
		if cmd.ProcessState.ExitCode() != 1 || stderr.String() != "Error: context canceled\n" {
			t.Errorf("after %v the command ended with %v and %q, want the exit code 1 and the command's own error", sig, err, stderr)
		}
	}
}

func TestASecondSignalEndsTheProcess(t *testing.T) {
	cmd, stderr := waiting(t, "stays")

	ended := make(chan error, 1)

	go func() { ended <- cmd.Wait() }()

	// The process takes a moment to let go of the signals after the first, so one more may be the second.
	for {
		_ = cmd.Process.Signal(os.Interrupt)

		select {
		case err := <-ended:
			status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
			if !ok || status.Signal() != syscall.SIGINT {
				t.Errorf("the command ended with %v and %q, want the second interrupt to end it", err, stderr)
			}

			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func TestRunAsksNothingWithoutATerminal(t *testing.T) {
	dir := t.TempDir()
	cert, key := fake.ClientCertificate(t)

	for name, content := range map[string]string{
		"config.yml": "remotes:\n  home:\n    addr: https://127.0.0.1:1\n",
		"client.crt": cert,
		"client.key": fake.PasswordKey(t, key, "secret"),
	} {
		err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}

	cmd := command(t, "status", "--cluster", "home")
	cmd.Env = append(cmd.Env, "INCUS_CONF="+dir, "INCUS_GLOBAL_CONF="+t.TempDir())
	cmd.Stdin = strings.NewReader("secret\n")

	out, err := cmd.CombinedOutput()
	if cmd.ProcessState.ExitCode() != 2 || !strings.Contains(string(out), "stdin isn't a terminal to ask for the password") {
		t.Errorf("status with a locked key ended with %v and %q, want the exit code 2 and no question", err, out)
	}
}

// answering gives the process input as its stdin, and prompts is what it printed on stderr since.
func answering(t *testing.T, input string) (prompts func() string) {
	t.Helper()

	stdin, stderr := os.Stdin, os.Stderr
	t.Cleanup(func() { os.Stdin, os.Stderr = stdin, stderr })

	in, answer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}

	printed, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}

	_, err = answer.WriteString(input)
	if err != nil {
		t.Fatal(err)
	}

	_ = answer.Close()
	os.Stdin, os.Stderr = in, out

	return func() string {
		_ = out.Close()

		text, err := io.ReadAll(printed)
		if err != nil {
			t.Fatal(err)
		}

		return string(text)
	}
}

func TestConfirmTakesYesAlone(t *testing.T) {
	for input, want := range map[string]bool{"yes\n": true, " yes \n": true, "y\n": false, "Yes\n": false, "\n": false} {
		prompts := answering(t, input)

		got, err := start.Confirm("Go on? ")
		if got != want || err != nil {
			t.Errorf("the answer %q is %t, %v, want %t", input, got, err, want)
		}

		printed := prompts()
		if printed != "Go on? " {
			t.Errorf("confirm printed %q, want the prompt", printed)
		}
	}
}

func TestConfirmTakesTheEndOfStdinAsNo(t *testing.T) {
	prompts := answering(t, "yes")

	got, err := start.Confirm("Go on? ")
	if got || err != nil {
		t.Errorf("a line without an end is %t, %v, want no", got, err)
	}

	printed := prompts()
	if printed != "Go on? \n" {
		t.Errorf("confirm printed %q, want the prompt and a line break", printed)
	}
}

func TestPasswordNeedsATerminal(t *testing.T) {
	prompts := answering(t, "secret\n")

	got, err := start.Password(t.Context(), "client.key")
	printed := prompts()

	if got != "" || err == nil || printed != "" {
		t.Errorf("password without a terminal = %q, %v and the prompt %q, want an error alone", got, err, printed)
	}
}
