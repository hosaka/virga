package example

import (
	"context"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"hosaka.cc/virga/internal/engine"
)

// interruptGrace is how long a command may take to end once interrupted, more than the 45 seconds virga test gives what it runs.
const interruptGrace = 60 * time.Second

// interruptible is ctx, cancelled at SIGINT, SIGQUIT, SIGTERM, SIGHUP or SIGPIPE, and once the process that started this one is gone. None of the signals ends this process until the returned function is called, so its cleanups run.
func interruptible(ctx context.Context) (context.Context, context.CancelFunc) {
	parent := os.Getppid()

	ctx, release := signal.NotifyContext(ctx, append(engine.Interrupts(), syscall.SIGQUIT, syscall.SIGPIPE)...)
	ctx, cancel := context.WithCancel(ctx)

	go func() {
		// release would let the first write to the gone parent's pipe end this process.
		defer cancel()

		tick := time.NewTicker(time.Second)
		defer tick.Stop()

		for os.Getppid() == parent {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()

	return ctx, release
}

// endable puts cmd in a process group of its own and has it end with one interrupt when its context is cancelled, killed interruptGrace later.
func endable(cmd *exec.Cmd) {
	// The group keeps a terminal's Ctrl-C from reaching virga as a second interrupt, which would kill it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGINT) }
	cmd.WaitDelay = interruptGrace
}
