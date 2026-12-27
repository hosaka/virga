package runtime

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// Interrupts are the signals that end a run: SIGINT, SIGTERM, and SIGHUP unless it's ignored, as under nohup. Asking for a signal stops it being ignored.
func Interrupts() []os.Signal {
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) {
		signals = append(signals, syscall.SIGHUP)
	}

	return signals
}

// Interruptible is f's error, with a context that ends at the first of Interrupts. It holds every one of them until f ends. A process that handles none of them itself then ends by the one it got, without its cleanups.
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
