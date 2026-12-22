package runtime

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

// Interrupts are the signals that end a run: SIGINT, SIGTERM, and SIGHUP unless it's ignored, as under nohup. Asking for a signal stops it being ignored.
func Interrupts() []os.Signal {
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) {
		signals = append(signals, syscall.SIGHUP)
	}

	return signals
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
