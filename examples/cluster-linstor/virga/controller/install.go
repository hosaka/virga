package controller

import (
	"cmp"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

// instance is the controller's, as main.tf names it.
const instance = "linstor-controller"

// installDeadline bounds the install, most of which is downloads.
const installDeadline = 10 * time.Minute

// answerDeadline is how long an upgraded controller may take to answer.
const answerDeadline = 5 * time.Minute

// stderrTail is how many of its last stderr lines a failed install gives.
const stderrTail = 20

//go:embed install.sh
var installScript string

// execute runs command in the controller's instance and is its exit code. Tests set it.
var execute = inInstance

// installStep installs the controller's package at version, the one the satellites run.
func installStep(c *model.Cluster, version string) plan.Step {
	return plan.Step{
		Name: "install linstor-controller " + version,
		Say:  fmt.Sprintf("install linstor-controller %s from packages.linbit.com in the instance %s, with install.sh", version, instance),
		Do: func(ctx context.Context, a *plan.Action) error {
			return plan.Final(install(ctx, a, c, version))
		},
	}
}

// upgradeStep installs the controller's package at the satellite version the members staged, which is known only once it runs.
func upgradeStep(c *model.Cluster) plan.Step {
	return plan.Step{
		Name: "upgrade LINSTOR's controller",
		Say:  fmt.Sprintf("install linstor-controller from packages.linbit.com in the instance %s, with install.sh, at the version of the satellites the members staged", instance),
		Do: func(ctx context.Context, a *plan.Action) error {
			now := cmp.Or(a.Target.Earlier, c)

			version, err := linstor.StagedVersion(now)
			if err != nil {
				return plan.Final(err)
			}

			err = notStopped(now)
			if err != nil {
				return plan.Final(err)
			}

			return plan.Final(install(ctx, a, c, version))
		},
		Done:     linstor.ControllerUpgraded,
		Deadline: answerDeadline,
	}
}

// notStopped holds unless the controller's instance is stopped, and says how to start it. Incus starts none on a member that is Evacuated.
func notStopped(c *model.Cluster) error {
	for _, i := range cluster.From(c).Instances {
		if i.Project != api.ProjectDefaultName || i.Name != instance || i.Status != api.Stopped.String() {
			continue
		}

		start := "Start it with incus start <remote>:" + instance
		if c.Members[i.Member].Status == model.Evacuated {
			start = "Bring it back with incus cluster restore <remote>:" + i.Member
		}

		return fmt.Errorf("%s isn't running. %s, then resume the operation", instance, start)
	}

	return nil
}

// install runs install.sh in the controller's instance, its output going to the run's log.
func install(ctx context.Context, a *plan.Action, c *model.Cluster, version string) error {
	ctx, cancel := context.WithTimeout(ctx, installDeadline)
	defer cancel()

	stdout, stderr := &lines{prefix: "install.sh stdout: ", log: a.Log}, &lines{prefix: "install.sh stderr: ", log: a.Log}

	// An argument, since a command of the script that reads stdin would swallow what is left of a script there.
	code, err := execute(ctx, a, c, []string{"sh", "-c", installScript, "install.sh", version}, strings.NewReader(""), stdout, stderr)

	switch {
	case err == nil && code == 0:
		return nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return fmt.Errorf("install.sh didn't end within %s. Its stderr ended with: %s", installDeadline, stderr.tail())
	case err != nil:
		return fmt.Errorf("install.sh in %s: %w", instance, err)
	default:
		return fmt.Errorf("install.sh exited with %d. Its stderr ended with: %s", code, stderr.tail())
	}
}

// inInstance runs command in the controller's instance through the cluster's API.
func inInstance(ctx context.Context, a *plan.Action, c *model.Cluster, command []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	srv, err := a.Target.Cluster(ctx, cmp.Or(a.Target.Earlier, c))
	if err != nil {
		return 0, err
	}

	done := make(chan bool)

	op, err := srv.ExecInstance(instance, api.InstanceExecPost{Command: command, WaitForWS: true}, &incus.InstanceExecArgs{
		Stdin: stdin, Stdout: stdout, Stderr: stderr, DataDone: done,
	})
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

	code, ok := op.Get().Metadata["return"].(float64)
	if !ok {
		return 0, errors.New("no exit code")
	}

	return int(code), nil
}

// lines logs each line written to it and keeps the last ones.
type lines struct {
	prefix string
	log    func(lines ...string)

	mu      sync.Mutex
	partial string
	last    []string
}

// Write logs the lines that p completes.
func (l *lines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	complete := strings.Split(l.partial+string(p), "\n")
	l.partial = complete[len(complete)-1]

	for _, line := range complete[:len(complete)-1] {
		l.log(l.prefix + line)
		l.last = append(l.last, line)
	}

	l.last = l.last[max(0, len(l.last)-stderrTail):]

	return len(p), nil
}

// tail is the last lines written, one that no newline ended included.
func (l *lines) tail() string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return strings.TrimSpace(strings.Join(append(l.last, l.partial), "\n"))
}
