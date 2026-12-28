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

// Exec runs command in the instance of srv's project with an empty stdin, and is its exit code once its output is complete.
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
