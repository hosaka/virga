// Package virga runs routine operations on Incus and IncusOS clusters and tests them on a virtual copy.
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

	"hosaka.cc/virga/adapter"
	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/seam"
	"hosaka.cc/virga/topology"
)

// Setup is what a binary is built with: its modules, the layers it knows above the engine's, the topology of its environments and the seam manifest of its repository, nil when no module works on it.
type Setup struct {
	Modules  []module.Module
	Layers   []layer.Layer
	Topology *topology.Topology
	Seam     *seam.Manifest
}

// Topology is the topology in data, which a virga directory's main embeds from its file. When data isn't one, it prints why in one line to stderr and exits with code 2.
func Topology(file string, data []byte) *topology.Topology {
	t, err := topology.Parse(data)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "Error: %s: %v\n", filepath.Join(os.Getenv(adapter.DirEnv), file), err)
		os.Exit(2) //nolint:revive // Only a main's setup calls Topology.
	}

	return t
}

// Run runs the command line the binary was given, cancelled by runtime.Interrupts: SIGINT, SIGTERM, and SIGHUP unless it's ignored. It exits with the command's exit code.
func Run(s Setup) {
	ctx, stop := signal.NotifyContext(context.Background(), runtime.Interrupts()...)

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
