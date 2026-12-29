// Package virga is the start of a Virga binary. Virga runs routine operations
// on clusters of Incus and IncusOS, and it tests them on a virtual copy of the
// cluster.
//
// A repository that uses Virga has a virga/ directory, which is a Go module
// with a main package. Its main.go fills a [Setup] and gives it to [Run]:
//
//	//go:embed topology.yaml
//	var topologyYAML []byte
//
//	var setup = virga.Setup{
//		Modules:  []module.Module{incusos.Module{}, cluster.Module{}},
//		Topology: virga.Topology("topology.yaml", topologyYAML),
//		Layers:   []layer.Layer{cluster.Clustered},
//	}
//
//	func main() { virga.Run(setup) }
//
// Inside that repository, the virga command builds the directory and runs the
// result, so every command has the modules and the topology of the repository.
// The command virga init writes a first main.go.
//
// # Where to read on
//
// These packages are for the code in a virga/ directory:
//
//   - [module] has the interface that a module of your own implements.
//   - [hosaka.cc/virga/model] has the state of a cluster that a module reads,
//     and the checks that judge it.
//   - [hosaka.cc/virga/op] and [hosaka.cc/virga/plan] declare an operation and
//     what it does.
//   - [hosaka.cc/virga/harness] has the tools of a test.
//   - [topology], [layer] and [seam] have the other fields of a [Setup].
//
// Virga's own modules are [hosaka.cc/virga/incusos], [hosaka.cc/virga/cluster],
// [hosaka.cc/virga/linstor], [hosaka.cc/virga/ovn] and [hosaka.cc/virga/tofu].
// A module of your own is written in the same way and uses what they export.
package virga

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"golang.org/x/term"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/internal/adapter"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/seam"
	"hosaka.cc/virga/topology"
)

// Setup is what a Virga binary is built with. The main.go of a virga/ directory
// fills one and gives it to [Run], and the tests in that directory give the
// same value to the test harness.
type Setup struct {
	// Modules are the modules that the binary loads. Virga's commands, its
	// checks and the columns of virga status come from them. Virga sorts
	// the list so that a module comes after the modules that it reads.
	Modules []module.Module

	// Layers are the layers that the binary knows above Virga's own layers,
	// which are empty and installed. A layer is the saved state of an
	// environment at one point of its build. The commands virga env create
	// --layer and virga env rebuild take the names of these layers, and a
	// test starts from one of them.
	Layers []layer.Layer

	// Topology is the description of the cluster that the environments are
	// made from. Its name is the default of --env. Get it from the function
	// Topology.
	Topology *topology.Topology

	// Seam is the seam manifest of the repository, which says how Virga
	// gives the repository's OpenTofu code its inputs in a test. It is nil
	// when no module works on that code.
	Seam *seam.Manifest
}

// Topology parses data as a topology and returns it. data is the content of the
// topology's file, which main.go embeds, and file is the name of that file in
// the virga/ directory, for the error message.
//
// If data is not a valid topology, Topology prints the reason in one line on
// stderr and exits with code 2. So call it only where a main package builds its
// [Setup].
func Topology(file string, data []byte) *topology.Topology {
	t, err := topology.Parse(data)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "Error: %s: %v\n", filepath.Join(os.Getenv(adapter.DirEnv), file), err)
		os.Exit(2) //nolint:revive // Only a main's setup calls Topology.
	}

	return t
}

// Run runs the command line that the process got, with the setup s, and exits
// with the exit code of the command. It doesn't return, so it is the last call
// of a main function.
//
// SIGINT and SIGTERM cancel the command, and so does SIGHUP unless the process
// ignores it. A second signal has its default effect and ends the process at
// once.
//
// If stdin is a terminal, Run asks there before a command changes a real
// cluster, and for the password of a client key.
func Run(s Setup) {
	ctx, stop := signal.NotifyContext(context.Background(), engine.Interrupts()...)

	// Once the first signal cancelled ctx, a second has its default effect.
	context.AfterFunc(ctx, stop)

	c := cli.Config{Modules: s.Modules, Topology: s.Topology, Layers: s.Layers, Seam: s.Seam, Dir: os.Getenv(adapter.DirEnv)}
	if term.IsTerminal(int(os.Stdin.Fd())) {
		c.Confirm = confirm
		c.Password = func(file string) (string, error) { return password(ctx, file) }
	}

	code := cli.Run(ctx, c, os.Args[1:], os.Stdout, os.Stderr)

	stop()
	os.Exit(code) //nolint:revive // Run is the binary's main.
}

// confirm prints the prompt to stderr and is whether the line read from stdin is yes. A line that can't be read isn't.
func confirm(prompt string) (bool, error) {
	_, _ = fmt.Fprint(os.Stderr, prompt)

	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr)

		return false, nil
	}

	return strings.TrimSpace(line) == "yes", nil
}

// password prints a prompt to stderr and is the line read from the terminal on stdin without echo. When ctx ends, it restores the terminal and is ctx's error.
func password(ctx context.Context, file string) (string, error) {
	fd := int(os.Stdin.Fd())

	state, err := term.GetState(fd)
	if err != nil || ctx.Err() != nil {
		return "", cmp.Or(err, ctx.Err())
	}

	_, _ = fmt.Fprintf(os.Stderr, "password of %s: ", file)

	// The terminal doesn't echo the Enter.
	defer func() { _, _ = fmt.Fprintln(os.Stderr) }()

	var line []byte

	done := make(chan error, 1)

	go func() {
		var err error

		line, err = term.ReadPassword(fd)
		done <- err
	}()

	select {
	case err := <-done:
		return string(line), err
	case <-ctx.Done():
		return "", errors.Join(ctx.Err(), term.Restore(fd, state))
	}
}
