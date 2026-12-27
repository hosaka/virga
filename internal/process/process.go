// Package process runs an external process until it exits, whatever it leaves running.
package process

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// pipeSize is the most a pipe holds for an ordinary user.
const pipeSize = 1 << 20

// Options is how Run takes a process's output and ends it.
type Options struct {
	Stdout, Stderr func(line string)         // each line without its newline, each called from one goroutine
	Interrupt      func(cmd *exec.Cmd) error // tells the process to end once ctx ends
	Grace          time.Duration             // how long it may then take before it is killed
}

// Run starts cmd in a process group of its own and waits until it exits, however long a child it left holds its output. It is cmd's error, and ctx's when cmd exits with 0 after its interrupt.
func Run(ctx context.Context, cmd *exec.Cmd, o Options) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}

	stdout, err := newOutput(o.Stdout)
	if err != nil {
		return err
	}

	defer stdout.end()

	stderr, err := newOutput(o.Stderr)
	if err != nil {
		return errors.Join(err, stdout.w.Close())
	}

	defer stderr.end()

	cmd.Stdout, cmd.Stderr = stdout.w, stderr.w
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = nil // a CommandContext's would kill cmd as ctx ends

	err = feed(cmd)
	if err == nil {
		err = cmd.Start()
	}

	stdout.w.Close()
	stderr.w.Close()

	if err != nil {
		return err
	}

	return wait(ctx, cmd, o)
}

// feed gives cmd what its Stdin reads through a pipe that Wait closes at the exit. Wait would let exec's own copying go on for as long as a child holds the pipe.
func feed(cmd *exec.Cmd) error {
	stdin := cmd.Stdin

	_, isFile := stdin.(*os.File)
	if stdin == nil || isFile {
		return nil
	}

	cmd.Stdin = nil

	w, err := cmd.StdinPipe()
	if err != nil {
		return err
	}

	go func() {
		defer w.Close()

		_, _ = io.Copy(w, stdin)
	}()

	return nil
}

// wait waits until cmd exits, interrupts it once ctx ends and kills it when it outlasts the grace.
func wait(ctx context.Context, cmd *exec.Cmd, o Options) error {
	exited := make(chan error, 1)

	go func() { exited <- cmd.Wait() }()

	select {
	case err := <-exited:
		return err
	case <-ctx.Done():
	}

	interruptErr := o.Interrupt(cmd)

	var err error

	select {
	case err = <-exited:
	case <-time.After(o.Grace):
		_ = cmd.Process.Kill()
		err = <-exited
	}

	if err == nil && interruptErr == nil {
		return ctx.Err()
	}

	return err
}

// output is a pipe that a process writes to, whose lines are read until end.
type output struct {
	r, w  *os.File
	lines lines
	ended chan struct{} // closed once no line follows
}

// newOutput is an output that calls line with each line, from a goroutine of its own.
func newOutput(line func(string)) (*output, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}

	o := &output{r: r, w: w, lines: lines{line: line}, ended: make(chan struct{})}
	go o.read()

	return o, nil
}

// read gives the lines until the pipe ends or its deadline passes, then those the pipe still holds, which a deadline hides.
func (o *output) read() {
	defer close(o.ended)

	_, _ = io.Copy(&o.lines, o.r)
	_ = o.r.SetReadDeadline(time.Time{})

	drain(o.r, &o.lines)
	o.lines.flush()
}

// end returns once every line that was written before it is given, and waits for no other.
func (o *output) end() {
	_ = o.r.SetReadDeadline(time.Now())
	<-o.ended

	o.r.Close()
}

// drain writes what the pipe r holds to w without waiting for more, and no more than a pipe can hold when a child goes on writing.
func drain(r *os.File, w io.Writer) {
	conn, err := r.SyscallConn()
	if err != nil {
		return
	}

	buf := make([]byte, 32*1024)

	for left := pipeSize; left > 0; {
		n := 0

		// The callback is always done, so an empty pipe isn't waited on.
		err = conn.Read(func(fd uintptr) bool {
			n, _ = syscall.Read(int(fd), buf)

			return true
		})
		if err != nil || n <= 0 {
			return
		}

		_, _ = w.Write(buf[:n])
		left -= n
	}
}

// lines calls line with each line written to it, without its newline.
type lines struct {
	line    func(text string)
	partial []byte
}

// Write calls line with each line p completes.
func (l *lines) Write(p []byte) (int, error) {
	l.partial = append(l.partial, p...)

	for {
		line, rest, found := bytes.Cut(l.partial, []byte("\n"))
		if !found {
			return len(p), nil
		}

		l.line(string(line))
		l.partial = rest
	}
}

// flush calls line with what was written after the last newline, if anything was.
func (l *lines) flush() {
	if len(l.partial) > 0 {
		l.line(string(l.partial))
		l.partial = nil
	}
}

// Group is a process group.
type Group int

// Left is the group of what cmd left behind, false when the group is empty.
func Left(cmd *exec.Cmd) (Group, bool) {
	if cmd.Process == nil {
		return 0, false
	}

	g := Group(cmd.Process.Pid)

	return g, g.Alive()
}

// Alive reports whether the group has a process, be it one that ended and that nobody reaped. Once it has none, another group can take its id.
func (g Group) Alive() bool {
	return syscall.Kill(-int(g), 0) == nil
}

// End sends the group SIGTERM.
func (g Group) End() error {
	return syscall.Kill(-int(g), syscall.SIGTERM)
}

// Tail is the last lines it was given.
type Tail struct {
	n     int
	lines []string
}

// NewTail is a Tail of n lines.
func NewTail(n int) *Tail {
	return &Tail{n: n}
}

// Add adds a line.
func (t *Tail) Add(line string) {
	t.lines = append(t.lines, line)
	if len(t.lines) > t.n {
		t.lines = t.lines[1:]
	}
}

// Lines are the last lines, the newest last.
func (t *Tail) Lines() []string {
	return t.lines
}
