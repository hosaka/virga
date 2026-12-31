// Package start runs the command line of the process it is in, for virga.Run and for cmd/virga.
package start

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"golang.org/x/term"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/internal/engine"
)

// Run runs the process's command line with c and exits with the command's exit code. engine.Interrupts cancel the command, and when stdin is a terminal it asks c's questions there.
func Run(c cli.Config) {
	ctx, stop := signal.NotifyContext(context.Background(), engine.Interrupts()...)

	// Once the first signal cancelled ctx, a second has its default effect.
	context.AfterFunc(ctx, stop)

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
