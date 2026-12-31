//go:build system

package remove

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/harness"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/test/suite"
)

// personDeadline is how long the person by hand waits for the test to wait on them.
const personDeadline = 10 * time.Minute

// handTest is the kept environment, which TestClusterRemoveByHand and the person it plays share.
type handTest struct {
	suite.OnEnv
}

// TestClusterRemoveByCommand removes node-1 with the removal bound to the test script.
func TestClusterRemoveByCommand(t *testing.T) {
	suite.KeptAt(t, cluster.Clustered)

	l := suite.Kept(t)
	before := suite.RunDirs(t)
	c := harness.Start(t, l.Setup, cluster.Clustered, harness.Bindings{cluster.Remove: harness.Command("testdata/remove.sh")})

	if !strings.Contains(suite.NewLog(t, before), "layer clustered: restored") {
		t.Fatal("the log of harness.Start has no line that clustered is restored. suite.KeptAt and harness.Start may have given it different keys")
	}

	suite.Lose(t, c)
	out := suite.Printed(t, func(tb testing.TB) { c.Do(tb, suite.RemoveNode1) })

	for _, want := range []string{
		"command testdata/remove.sh: removing node-1 from " + l.Name + " for cluster.remove on a virtual cluster",
		"post node-1 isn't a member: ok",
	} {
		if !suite.HasLine(out, want) {
			t.Fatalf("the removal by the script printed %q, want the line %q", out, want)
		}
	}

	c.Eventually(t, cluster.Healthy)
	l.RequireLost(t, "node-1")
}

// TestClusterRemoveByHand removes node-1 with the removal bound to a person, whom a goroutine plays.
func TestClusterRemoveByHand(t *testing.T) {
	suite.KeptAt(t, cluster.Clustered)

	l := &handTest{OnEnv: suite.Kept(t)}
	c := harness.Start(t, l.Setup, cluster.Clustered, harness.Bindings{cluster.Remove: harness.ByHand})

	code, stdout, stderr := l.Virga(t, "env", "continue", l.Name)
	if code != 2 || !strings.Contains(stderr, "no test waits") {
		t.Fatalf("env continue with no test waiting = %d, %q, %q, want 2 and no test waits", code, stdout, stderr)
	}

	code, stdout, stderr = l.Virga(t, "env", "shell", l.Name, "--", "sh", "-c", `echo "$INCUS_CONF"; incus remote get-default; exit 3`)

	lines := strings.Split(stdout, "\n")
	if code != 3 || len(lines) < 2 || lines[0] == "" || lines[1] != l.Name {
		t.Fatalf("env shell -- sh = %d, %q, %q, want 3, INCUS_CONF and remote %s", code, stdout, stderr, l.Name)
	}

	_, err := os.Stat(lines[0])
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the shell's INCUS_CONF %s after it exited 3: %v, want it gone", lines[0], err)
	}

	suite.Lose(t, c)

	server := suite.Raw(t)
	ended := make(chan struct{})
	person := make(chan error, 1)

	go func() { person <- l.person(t, server, ended) }()

	r := suite.Recording(t, func(tb testing.TB) { c.Do(tb, suite.RemoveNode1) })
	close(ended)

	err = <-person
	if err != nil {
		t.Fatalf("the person: %v. The removal: %s", err, cmp.Or(r.Failure, "done"))
	}

	if r.Failure != "" {
		t.Fatal(r.Failure)
	}

	out := r.Out.String()

	for _, want := range []string{"check first: node-1 is lost", "1. remove node-1", "then Virga checks:", "by hand: done"} {
		if !strings.Contains(out, want) {
			t.Fatalf("the removal by hand printed %q, want %q", out, want)
		}
	}

	value, ok := suite.ProjectConfig(t, l.Name)["user.virga.continue"]
	if ok {
		t.Fatalf("after the removal by hand user.virga.continue is %q, want it gone", value)
	}

	c.Eventually(t, cluster.Healthy)
	l.RequireLost(t, "node-1")
}

// person waits until the test waits on them, removes node-1 with incus in virga env shell and runs virga env continue, after a removal that failed too. It gives up once ended is closed or after personDeadline.
func (l *handTest) person(t *testing.T, server incus.InstanceServer, ended <-chan struct{}) (err error) {
	// Logged at once, since the removal may still wait.
	defer func() {
		if err != nil {
			t.Logf("the person: %v", err)
		}
	}()

	err = l.awaitPause(server, ended)
	if err != nil {
		return err
	}

	code, stdout, stderr := l.Virga(t, "env", "shell", l.Name, "--", "incus", "cluster", "remove", "--force", "--yes", l.Name+":node-1")
	if code != 0 {
		err = fmt.Errorf("env shell -- incus cluster remove = %d, %q, %q, want 0", code, stdout, stderr)
	}

	// So the removal fails on its postconditions rather than waiting.
	code, stdout, stderr = l.Virga(t, "env", "continue", l.Name)
	if code != 0 {
		err = errors.Join(err, fmt.Errorf("env continue = %d, %q, %q, want 0", code, stdout, stderr))
	}

	return err
}

// awaitPause waits until user.virga.continue is waiting. It gives up once ended is closed or after personDeadline.
func (l *handTest) awaitPause(server incus.InstanceServer, ended <-chan struct{}) error {
	deadline := time.After(personDeadline)
	tick := time.NewTicker(time.Second)

	defer tick.Stop()

	for {
		p, _, err := server.GetProject(env.ProjectName(l.Name))
		if err != nil {
			return err
		}

		if p.Config["user.virga.continue"] == "waiting" {
			return nil
		}

		select {
		case <-ended:
			return errors.New("the removal ended before it waited for virga env continue")
		case <-deadline:
			return fmt.Errorf("user.virga.continue isn't waiting within %s, the project's keys are %v", personDeadline, slices.Sorted(maps.Keys(p.Config)))
		case <-tick.C:
		}
	}
}

// TestClusterStartLeavesALostNodeDown stops and starts a cluster that lost node-1 and removed it.
func TestClusterStartLeavesALostNodeDown(t *testing.T) {
	suite.KeptAt(t, cluster.Clustered)

	l := suite.Kept(t)

	// A subtest, so the environment's lock is released before env stop.
	lost := t.Run("lost", func(t *testing.T) {
		c := harness.Start(t, l.Setup, cluster.Clustered, nil)

		suite.Lose(t, c)
		c.Do(t, suite.RemoveNode1)
		c.Eventually(t, cluster.Healthy)
		l.RequireLost(t, "node-1")
	})
	if !lost {
		t.FailNow()
	}

	suite.RequireUnlocked(t, l.Name)

	code, stdout, stderr := l.Virga(t, "env", "stop", l.Name)
	if code != 0 {
		t.Fatalf("env stop = %d, %q, %q, want 0", code, stdout, stderr)
	}

	code, stdout, stderr = l.Virga(t, "env", "start", l.Name)
	if code != 0 || !strings.Contains(stdout, "left down, lost: node-1") {
		t.Fatalf("env start = %d, %q, %q, want 0 and node-1 left down", code, stdout, stderr)
	}

	machine, _, err := suite.Raw(t).UseProject(env.ProjectName(l.Name)).GetInstance("node-1")
	if err != nil || machine.StatusCode == api.Running {
		t.Fatalf("node-1's machine after env start: %v, %v, want it not running", machine, err)
	}

	requireHealthy(t, l)
}

// TestClusterStartRefusesALostMember starts a cluster that lost node-1 and still has it as a member, then removes it and starts again.
func TestClusterStartRefusesALostMember(t *testing.T) {
	suite.KeptAt(t, cluster.Clustered)

	l := suite.Kept(t)

	// A subtest, so the environment's lock is released before env stop.
	lost := t.Run("lost", func(t *testing.T) {
		c := harness.Start(t, l.Setup, cluster.Clustered, nil)

		suite.Lose(t, c)
		l.RequireLost(t, "node-1")
	})
	if !lost {
		t.FailNow()
	}

	suite.RequireUnlocked(t, l.Name)

	// By force, since a power-off needs every member.
	l.RequireCode(t, 0, "env", "stop", "--force", l.Name)

	begun := time.Now()
	code, stdout, stderr := l.Virga(t, "env", "start", l.Name)
	took := time.Since(begun)

	if code != 1 || !strings.Contains(stderr, "virga cluster remove node-1 --env "+l.Name) || took >= 5*time.Minute {
		t.Fatalf("env start with a lost member = %d, %q, %q after %s, want 1 and the removal of node-1 within 5 minutes", code, stdout, stderr, took)
	}

	requireNoneUnfinished(t, l)

	l.RequireCode(t, 0, "cluster", "remove", "node-1", "--env", l.Name)

	code, stdout, stderr = l.Virga(t, "env", "start", l.Name)
	if code != 0 || !strings.Contains(stdout, "left down, lost: node-1") {
		t.Fatalf("env start after the removal = %d, %q, %q, want 0 and node-1 left down", code, stdout, stderr)
	}

	requireHealthy(t, l)
}

// requireNoneUnfinished checks that virga operation list has no unfinished operation of the environment.
func requireNoneUnfinished(t *testing.T, l suite.OnEnv) {
	t.Helper()

	code, stdout, stderr := l.Virga(t, "operation", "list", "--format", "json")
	if code != 0 {
		t.Fatalf("operation list = %d, %q, want 0", code, stderr)
	}

	var list []engine.Record

	err := json.Unmarshal([]byte(stdout), &list)
	if err != nil {
		t.Fatalf("operation list --format json: %v", err)
	}

	for _, r := range list {
		if r.Target == l.Name && r.Status == engine.Unfinished {
			t.Errorf("the operation %s, %s, is unfinished, want none", r.ID, r.Operation)
		}
	}
}

// requireHealthy checks that the environment's cluster is healthy on an observation of its own.
func requireHealthy(t *testing.T, l suite.OnEnv) {
	t.Helper()

	m, err := module.Observe(t.Context(), engine.ForEnv(suite.Open(t, l.Name)), l.Setup.Modules)
	if err != nil {
		t.Fatalf("observing the cluster: %v", err)
	}

	err = cluster.Healthy(m)
	if err != nil {
		t.Fatalf("the cluster after env start isn't healthy: %v", err)
	}
}
