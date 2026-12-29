package runtime

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// Interrupts returns the signals that end a run: SIGINT and SIGTERM, and SIGHUP
// unless the process ignores it, as a process under nohup does. A process that
// asks for a signal no longer ignores it, so Interrupts leaves an ignored
// SIGHUP out.
func Interrupts() []os.Signal {
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) {
		signals = append(signals, syscall.SIGHUP)
	}

	return signals
}

// Interruptible calls f and returns the error of f. f gets a context that ends
// when ctx ends, and when the process gets one of the signals of [Interrupts].
// So f can stop its work and clean up after a signal.
//
// While f runs, Interruptible takes every one of those signals, so none of them
// ends the process. If a signal came, Interruptible sends the first one to the
// process again after f returned. A process without a handler of its own for
// the signal, such as a test binary, ends by it then, and the code after the
// call doesn't run. If a handler of the caller took the signal too and ended
// ctx, Interruptible doesn't send it again.
func Interruptible(ctx context.Context, f func(ctx context.Context) error) error {
	working, cancel := context.WithCancel(ctx)
	defer cancel()

	signals, taken := make(chan os.Signal, 1), make(chan struct{})
	signal.Notify(signals, Interrupts()...)

	var first os.Signal

	go func() {
		defer close(taken)

		first = <-signals // nil once signals is closed

		cancel()
	}()

	// f can end the goroutine too, as a failed test does.
	defer func() {
		// Stop returns once every signal that came before it is in the channel.
		signal.Stop(signals)
		close(signals)
		<-taken

		if first != nil {
			passOn(ctx, first)
		}
	}()

	return f(working)
}

// passOn sends this process the signal s again, unless a handler of the caller's took it too and ended ctx.
func passOn(ctx context.Context, s os.Signal) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(100 * time.Millisecond):
	}

	self, err := os.FindProcess(os.Getpid())
	if err == nil {
		err = self.Signal(s)
	}

	if err == nil {
		time.Sleep(time.Second) // the signal ends the process meanwhile
	}
}

// holdInterrupts takes Interrupts from when ctx ends until release, so none of them ends this process, and says so in the log. Before ctx ends they're left as they are, since a test binary handles none.
func (r *Run) holdInterrupts(ctx context.Context) (release func()) {
	held, holding := make(chan os.Signal, 1), make(chan struct{})

	stop := context.AfterFunc(ctx, func() {
		defer close(holding)

		signal.Notify(held, Interrupts()...)
		r.Log("the run's context ended, and interrupts are held until its client configuration is removed")
	})

	return func() {
		if !stop() {
			<-holding
		}

		signal.Stop(held)
	}
}
