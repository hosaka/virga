package cli

import (
	"os"
	"os/signal"
	"syscall"

	"hosaka.cc/virga/runtime"
)

// heldSignals is how many signals wait while no child runs to take them. One that finds no room is lost.
const heldSignals = 64

// holdSignals takes runtime.Interrupts and SIGQUIT until release, so none of them ends this process.
func holdSignals() (signals <-chan os.Signal, release func()) {
	held := make(chan os.Signal, heldSignals)
	signal.Notify(held, append(runtime.Interrupts(), syscall.SIGQUIT)...)

	return held, func() { signal.Stop(held) }
}
