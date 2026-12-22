package probe

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
)

// A process that starts with VIRGA_PROBE set is the probe and nothing else.
func init() {
	_, ok := os.LookupEnv("VIRGA_PROBE")
	if ok {
		os.Exit(run(os.Args[1:], os.Stdout))
	}
}

// run is the probe's process, given its arguments: the container's init without any, write or read.
func run(args []string, stdout io.Writer) int {
	switch {
	case len(args) == 0:
		return initProcess()
	case args[0] == "write" && len(args) == 3:
		return done(stdout, write(args[1], args[2]))
	case args[0] == "read" && len(args) == 2:
		return done(stdout, read(args[1], stdout))
	default:
		_, _ = fmt.Fprintf(stdout, "probe: %q is none of its modes: no arguments for the container's init, write <path> <text> and read <path>\n", strings.Join(args, " "))

		return 2
	}
}

// trailer ends the output of a mode that ended without an error, so an output cut short shows.
const trailer = "\nprobe: ok\n"

// done is the exit code of a mode that ended with err. It prints err, or trailer when there is none.
func done(stdout io.Writer, err error) int {
	if err == nil {
		_, _ = io.WriteString(stdout, trailer)

		return 0
	}

	_, _ = fmt.Fprintf(stdout, "probe: %v\n", err)

	return 1
}

// initProcess reaps the container's orphans until it is told to stop.
func initProcess() int {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGPWR, syscall.SIGTERM, syscall.SIGINT)

	// A channel of its own, so a child's exit never crowds out a stop.
	child := make(chan os.Signal, 1)
	signal.Notify(child, syscall.SIGCHLD)

	for {
		select {
		case <-stop:
			return 0
		case <-child:
			reap()
		}
	}
}

// reap waits for every child that has exited.
func reap() {
	for {
		pid, err := syscall.Wait4(-1, nil, syscall.WNOHANG, nil)
		if pid <= 0 || err != nil {
			return
		}
	}
}

// write writes text to path and syncs the file and its directory.
func write(path, text string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}

	_, err = f.WriteString(text)
	if err == nil {
		err = f.Sync()
	}

	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}

	return syncPath(filepath.Dir(path))
}

// syncPath syncs the file or directory at path.
func syncPath(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}

	return errors.Join(f.Sync(), f.Close())
}

// read prints the file at path.
func read(path string, stdout io.Writer) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	_, err = stdout.Write(data)

	return err
}
