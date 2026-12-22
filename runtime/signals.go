package runtime

import (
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
