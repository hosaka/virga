// Package virga runs routine operations on Incus and IncusOS clusters and tests them on a virtual copy.
package virga

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

// Setup is what a binary is built with: its modules and the topology of its environments.
type Setup struct {
	Modules  []module.Module
	Topology *topology.Topology
}

// Run runs the command line the binary was given, cancelled by SIGINT and SIGTERM, and exits with its exit code.
func Run(s Setup) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)

	// Once the first signal cancelled ctx, a second has its default effect.
	context.AfterFunc(ctx, stop)

	code := cli.Run(ctx, cli.Config{Modules: s.Modules, Topology: s.Topology}, os.Args[1:], os.Stdout, os.Stderr)

	stop()
	os.Exit(code) //nolint:revive // Run is the binary's main.
}
