package cli

import (
	"os"
	"os/signal"
	"syscall"
)

// heldSignals is how many signals wait while no child runs to take them. One that finds no room is lost.
const heldSignals = 64

// Interrupts are the signals that end a run: SIGINT, SIGTERM, and SIGHUP unless it's ignored, as under nohup. Asking for a signal stops it being ignored.
func Interrupts() []os.Signal {
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) {
		signals = append(signals, syscall.SIGHUP)
	}

	return signals
}

// holdSignals takes Interrupts and SIGQUIT until release, so none of them ends this process.
func holdSignals() (signals <-chan os.Signal, release func()) {
	held := make(chan os.Signal, heldSignals)
	signal.Notify(held, append(Interrupts(), syscall.SIGQUIT)...)

	return held, func() { signal.Stop(held) }
}
