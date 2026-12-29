package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"hosaka.cc/virga/internal/engine"
)

// DetachedEnv is set for the process --detach starts.
const DetachedEnv = "VIRGA_DETACHED"

// Detached reports whether this process was started by --detach.
func Detached() bool {
	return os.Getenv(DetachedEnv) == "1"
}

// takeInterval is how often handOver reads whether the detached process took the record.
const takeInterval = 200 * time.Millisecond

// The files in the run's directory that the detached process prints to.
const (
	detachedStdout = "detached.stdout"
	detachedStderr = "detached.stderr"
)

// children are the processes handOver started that haven't ended, which a test waits for.
var children sync.WaitGroup

// handOver starts this binary as virga operation resume <id> --yes and returns once the record has its run.
func (a *app) handOver(cmd *cobra.Command, id string) error {
	records := engine.OpenRecords("")

	rec, err := records.Get(id)
	if err != nil {
		return err
	}

	runs := len(rec.Runs)

	child, ended, err := a.startDetached(id)
	if err != nil {
		return fmt.Errorf("the detached process of operation %s: %w. The operation is unfinished. %s", id, err, engine.GoOn(id))
	}

	tick := time.NewTicker(takeInterval)
	defer tick.Stop()

	for {
		gone := false

		select {
		case <-cmd.Context().Done():
			_ = child.Process.Signal(syscall.SIGTERM)
			<-ended

			return a.relay(cmd, id)
		case <-ended:
			gone = true
		case <-tick.C:
		}

		rec, err = records.Get(id)

		switch {
		case err != nil:
			return err
		case len(rec.Runs) > runs:
			a.say(operationKind, fmt.Sprintf("operation %s: detached, virga operation wait %s waits for it", id, id))

			return nil
		case gone:
			return a.relay(cmd, id)
		}
	}
}

// startDetached starts virga operation resume <id> --yes in a session of its own, printing to the run's directory, and is the process and a channel closed once it ended.
func (a *app) startDetached(id string) (*exec.Cmd, <-chan struct{}, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, nil, err
	}

	stdout, err := os.OpenFile(filepath.Join(a.run.Dir, detachedStdout), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, nil, err
	}

	defer stdout.Close()

	stderr, err := os.OpenFile(filepath.Join(a.run.Dir, detachedStderr), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, nil, err
	}

	defer stderr.Close()

	args := []string{"operation", "resume", id, "--yes"}
	if a.format == formatJSON {
		args = append(args, "--format", "json")
	}

	child := exec.Command(exe, args...)
	child.Env = append(os.Environ(), DetachedEnv+"=1")
	child.Stdout, child.Stderr = stdout, stderr
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

	err = child.Start()
	if err != nil {
		return nil, nil, err
	}

	a.run.Log(fmt.Sprintf("started process %d: %s", child.Process.Pid, strings.Join(child.Args, " ")))

	ended := make(chan struct{})

	children.Add(1)

	go func() {
		defer children.Done()

		// Its record and what it printed say how it ended.
		_ = child.Wait()

		close(ended)
	}()

	return child, ended, nil
}

// relay copies what the detached process printed to this one's stdout and stderr, and is the error that it ended before it took operation id.
func (a *app) relay(cmd *cobra.Command, id string) error {
	err := errors.Join(
		copyFile(a.stdout, filepath.Join(a.run.Dir, detachedStdout)),
		copyFile(cmd.ErrOrStderr(), filepath.Join(a.run.Dir, detachedStderr)),
	)

	return errors.Join(fmt.Errorf("the background process ended before it began with operation %s, which is unfinished. %s", id, engine.GoOn(id)), err)
}

// detachedOutput is the detached.stderr in the directory of rec's last run or the one before it, which started that one, "" when neither has one.
func detachedOutput(stateDir string, rec engine.Record) string {
	for _, id := range slices.Backward(rec.Runs[max(0, len(rec.Runs)-2):]) {
		path := filepath.Join(engine.RunDir(stateDir, id), detachedStderr)

		_, err := os.Stat(path)
		if err == nil {
			return path
		}
	}

	return ""
}

// copyFile copies the file at path to w.
func copyFile(w io.Writer, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}

	defer f.Close()

	_, err = io.Copy(w, f)

	return err
}
