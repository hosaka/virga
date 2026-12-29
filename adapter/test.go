package adapter

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"syscall"
	"time"
)

// testGrace is how long the tests may take to end once interrupted, before what is left of them is killed. It is over the 30 seconds that tofu gets to save its state. Tests shorten it.
var testGrace = 45 * time.Second

// TestOptions is how Test runs a virga directory's scenarios.
type TestOptions struct {
	ReuseStale     bool
	Replace        bool     // replace work done by hand in the environment
	Args           []string // go test's own flags
	Stdout, Stderr io.Writer
}

// Test runs the scenarios of dir and returns go test's exit code. Once ctx ends it interrupts them, waits for them to end and is ctx's error.
func Test(ctx context.Context, dir string, o TestOptions) (int, error) {
	goTool, err := exec.LookPath("go")
	if err != nil {
		return 0, ErrNoGo
	}

	// The packages come first, since go test reads what follows -args or a flag it doesn't know as the test binary's.
	args := []string{"test", "-tags", "virga", "-count=1", "-p", "1", "-timeout", "120m", "-v", "./..."}
	args = append(args, o.Args...)

	cmd := exec.CommandContext(ctx, goTool, args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "CGO_ENABLED=0")
	cmd.Stdout, cmd.Stderr = o.Stdout, o.Stderr

	if o.ReuseStale {
		cmd.Env = append(cmd.Env, "VIRGA_REUSE_STALE=1")
	}

	if o.Replace {
		cmd.Env = append(cmd.Env, "VIRGA_REPLACE=1")
	}

	var deadline time.Time

	// The go tool doesn't pass an interrupt on to the test binary, so its whole process group gets it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = testGrace
	cmd.Cancel = func() error {
		deadline = time.Now().Add(testGrace)

		return syscall.Kill(-cmd.Process.Pid, syscall.SIGINT)
	}

	err = cmd.Run()

	if ctx.Err() != nil {
		if cmd.Process != nil {
			endGroup(cmd.Process.Pid, deadline)
		}

		return 0, ctx.Err()
	}

	exit, isExit := errors.AsType[*exec.ExitError](err)
	if isExit && exit.Exited() {
		return exit.ExitCode(), nil
	}

	if err != nil {
		return 0, fmt.Errorf("go test: %w", err)
	}

	return 0, nil
}

// endGroup waits until the process group pgid is empty, and kills what is left of it at deadline.
func endGroup(pgid int, deadline time.Time) {
	for syscall.Kill(-pgid, 0) == nil && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}

	_ = syscall.Kill(-pgid, syscall.SIGKILL)
}
