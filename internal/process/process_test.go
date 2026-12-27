package process_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"syscall"
	"testing"
	"time"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/internal/process"
)

// grace is how long a process of these tests may take to end once interrupted.
const grace = 200 * time.Millisecond

// script is a process of ctx that runs body in a shell. What it leaves running is killed with the test.
func script(ctx context.Context, t *testing.T, body string) *exec.Cmd {
	t.Helper()

	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", body)

	t.Cleanup(func() {
		left, ok := process.Left(cmd)
		if ok {
			_ = syscall.Kill(-int(left), syscall.SIGKILL)
		}
	})

	return cmd
}

// run is what Run gives for cmd, whose stdout's lines go to line and whose interrupt is a SIGTERM to its group. It fails the test when Run takes 5 seconds.
func run(ctx context.Context, t *testing.T, cmd *exec.Cmd, line func(string)) error {
	t.Helper()

	ended := make(chan error, 1)

	go func() {
		ended <- process.Run(ctx, cmd, process.Options{
			Stdout:    line,
			Stderr:    func(string) {},
			Interrupt: func(cmd *exec.Cmd) error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) },
			Grace:     grace,
		})
	}()

	select {
	case err := <-ended:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("Run() goes on after 5s")

		return nil
	}
}

func TestRunGivesEveryLine(t *testing.T) {
	var got, want []string

	for i := range 5000 {
		want = append(want, fmt.Sprintf("line %d", i+1))
	}

	// The script exits while the first line is taken, so most of the others are still in the pipe then.
	slow := func(line string) {
		if len(got) == 0 {
			time.Sleep(200 * time.Millisecond)
		}

		got = append(got, line)
	}

	err := run(t.Context(), t, script(t.Context(), t, `i=1; while [ "$i" -lt 5000 ]; do echo "line $i"; i=$((i + 1)); done; printf 'line 5000'`), slow)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("Run() = %v with %d lines, want nil and the 5000 in order", err, len(got))
	}
}

func TestRunDoesNotWaitForAChild(t *testing.T) {
	tests := []struct{ name, body string }{
		{"that holds stdout", "sleep 60 & echo $!; exit 0"},
		{"that holds stdin", "exec 3<&0; sleep 60 <&3 >/dev/null 2>&1 & echo $!; exit 0"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string

			cmd := script(t.Context(), t, tt.body)
			cmd.Stdin = bytes.NewReader(make([]byte, 1<<20)) // more than a pipe takes at once

			err := run(t.Context(), t, cmd, func(line string) { got = append(got, line) })
			if err != nil || len(got) != 1 {
				t.Fatalf("Run() = %v with the lines %q, want nil and the child's id", err, got)
			}

			child, err := strconv.Atoi(got[0])
			if err != nil {
				t.Fatalf("the child's id: %v", err)
			}

			left, ok := process.Left(cmd)
			if !ok || !left.Alive() || !fake.Runs(child) {
				t.Fatalf("Left() = %d, %t, want the group of the child, which runs", left, ok)
			}

			err = left.End()
			if err != nil {
				t.Fatalf("End() = %v", err)
			}

			for deadline := time.Now().Add(5 * time.Second); fake.Runs(child); time.Sleep(10 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("the child runs 5s after End()")
				}
			}
		})
	}
}

func TestRunEndsUnderAChildThatGoesOnWriting(t *testing.T) {
	lines := 0

	// yes fills the pipe in each pause, so it is full at the exit and never empty after it.
	slow := func(string) {
		lines++
		if lines%10000 == 0 {
			time.Sleep(time.Millisecond)
		}
	}

	err := run(t.Context(), t, script(t.Context(), t, "yes & sleep 0.1; exit 0"), slow)
	if err != nil {
		t.Fatalf("Run() = %v after %d lines, want nil", err, lines)
	}
}

func TestRunKillsWhatIgnoresTheInterrupt(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var interrupted time.Time

	cmd := script(ctx, t, "trap '' TERM; echo ready; while :; do sleep 0.05; done")

	err := run(ctx, t, cmd, func(string) {
		interrupted = time.Now()

		cancel()
	})

	exit, ok := errors.AsType[*exec.ExitError](err)
	if !ok || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL || time.Since(interrupted) < grace {
		t.Fatalf("Run() = %v %s after the interrupt, want it killed after %s", err, time.Since(interrupted), grace)
	}
}

func TestRunWaitsForWhatTheInterruptEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var got []string

	err := run(ctx, t, script(ctx, t, "trap 'echo ending; exit 0' TERM; echo ready; while :; do sleep 0.05; done"), func(line string) {
		got = append(got, line)

		cancel()
	})
	if !errors.Is(err, context.Canceled) || !slices.Equal(got, []string{"ready", "ending"}) {
		t.Fatalf("Run() = %v with the lines %q, want the context's error and ready, ending", err, got)
	}
}

func TestLeftOfNothing(t *testing.T) {
	cmd := script(t.Context(), t, "exit 0")

	err := run(t.Context(), t, cmd, func(string) {})
	if err != nil {
		t.Fatalf("Run() = %v, want nil", err)
	}

	left, ok := process.Left(cmd)
	if ok {
		t.Fatalf("Left() = %d, want nothing", left)
	}

	left, ok = process.Left(exec.Command("/bin/sh"))
	if ok {
		t.Fatalf("Left() of a command that never ran = %d, want nothing", left)
	}
}
