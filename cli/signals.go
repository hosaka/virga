package cli

import (
	"os"
	"os/signal"
	"syscall"

	"hosaka.cc/virga/internal/engine"
)

// heldSignals is how many signals wait while no child runs to take them. One that finds no room is lost.
const heldSignals = 64

// holdSignals takes engine.Interrupts and SIGQUIT until release, so none of them ends this process.
func holdSignals() (signals <-chan os.Signal, release func()) {
	held := make(chan os.Signal, heldSignals)
	signal.Notify(held, append(engine.Interrupts(), syscall.SIGQUIT)...)

	return held, func() { signal.Stop(held) }
}
