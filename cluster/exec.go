package cluster

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"
)

// Exec runs command in an instance and returns the exit code of the command.
// instance is the name of the instance in the project that srv uses, so call
// UseProject on srv first for an instance of another project.
//
// The command gets an empty standard input. Exec writes the output of the
// command to stdout and stderr, and each can be nil when the caller doesn't
// need that output. Exec returns when the output is complete, and it writes
// nothing to stdout and stderr after it returned.
//
// An exit code other than 0 is no error. Exec returns an error when the request
// fails, when the output can't be copied, when Incus gives no exit code, and
// when ctx ends first.
//
// Exec changes the cluster only as far as the command does, but Incus takes a
// POST request for it. If the Observe of your module calls Exec, the module
// must also implement [module.ExecDescriber].
func Exec(ctx context.Context, srv incus.InstanceServer, instance string, command []string, stdout, stderr io.Writer) (int, error) {
	// The client copies the output on goroutines of its own, which an error leaves running.
	out, errOut := newGate(stdout), newGate(stderr)
	defer out.close()
	defer errOut.close()

	done := make(chan bool)
	args := &incus.InstanceExecArgs{Stdin: strings.NewReader(""), Stdout: out, Stderr: errOut, DataDone: done}

	op, err := srv.ExecInstance(instance, api.InstanceExecPost{Command: command, WaitForWS: true}, args)
	if err == nil {
		err = op.WaitContext(ctx)
	}

	if err != nil {
		return 0, err
	}

	select {
	case <-done:
	case <-ctx.Done():
		return 0, ctx.Err()
	}

	if args.DataErr != nil {
		return 0, args.DataErr
	}

	code, ok := op.Get().Metadata["return"].(float64)
	if !ok {
		return 0, errors.New("no exit code")
	}

	return int(code), nil
}

// gate passes writes to a writer until it is closed. It has no ReadFrom, so a copy can't go around it.
type gate struct {
	mu     sync.Mutex
	w      io.Writer
	closed bool
}

// newGate is an open gate to w, which drops what it is given when w is nil.
func newGate(w io.Writer) *gate {
	if w == nil {
		w = io.Discard
	}

	return &gate{w: w}
}

// Write passes p to the writer, and refuses once the gate is closed, which ends a copy.
func (g *gate) Write(p []byte) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.closed {
		return 0, io.ErrClosedPipe
	}

	return g.w.Write(p)
}

// close returns once no write is under way, and none reaches the writer afterwards.
func (g *gate) close() {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.closed = true
}
