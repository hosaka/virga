package install

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	osseed "github.com/lxc/incus-os/incus-osd/api/seed"
	"go.yaml.in/yaml/v4"

	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

// fakeMachine stands in for a machine during steps 3 and 4.
type fakeMachine struct {
	mu      sync.Mutex
	name    string
	console string
	ready   bool
	stopped bool
	journal func(call int) string
	calls   int
}

func (f *fakeMachine) Name() string { return f.name }

func (f *fakeMachine) AgentReady() (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.ready, nil
}

func (f *fakeMachine) ConsoleLog() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.console, nil
}

func (f *fakeMachine) Running() (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return !f.stopped, nil
}

func (f *fakeMachine) Exec(ctx context.Context, _ ...string) (string, error) {
	f.mu.Lock()
	f.calls++
	call := f.calls
	f.mu.Unlock()

	if ctx.Err() != nil {
		return "", ctx.Err()
	}

	return f.journal(call), nil
}

// shortWaits shrinks the deadlines to 200 ms and the intervals to 10 ms for one test.
func shortWaits(t *testing.T) {
	t.Helper()

	saved := []time.Duration{agentDeadline, installDeadline, readyDeadline, pollInterval, readyInterval}

	agentDeadline, installDeadline, readyDeadline = 200*time.Millisecond, 200*time.Millisecond, 200*time.Millisecond
	pollInterval, readyInterval = 10*time.Millisecond, 10*time.Millisecond

	t.Cleanup(func() {
		agentDeadline, installDeadline, readyDeadline, pollInterval, readyInterval = saved[0], saved[1], saved[2], saved[3], saved[4]
	})
}

func TestWaitAgentDetectsSecureBoot(t *testing.T) {
	shortWaits(t)

	m := &fakeMachine{name: "node-1", console: "BdsDxe: starting\r\nUnable to determine SecureBoot state. IncusOS will only boot on UEFI systems.\r\n"}
	start := time.Now()

	err := waitAgent(context.Background(), m)
	if !errors.Is(err, ErrSecureBoot) {
		t.Fatalf("waitAgent = %v, want ErrSecureBoot", err)
	}

	if !strings.HasPrefix(err.Error(), "node-1: ") {
		t.Fatalf("the error doesn't name the node: %v", err)
	}

	if time.Since(start) > agentDeadline/2 {
		t.Fatalf("waitAgent took %s, the deadline is %s", time.Since(start), agentDeadline)
	}
}

func TestSecureBootErrorSaysWhatToDo(t *testing.T) {
	err := howToRecreate(fmt.Errorf("node-1: %w", ErrSecureBoot), "lab")

	const want = "node-1: IncusOS needs Secure Boot, which this machine's UEFI firmware doesn't have. Delete the environment with virga env delete lab, then create it again with VIRGA_SECUREBOOT=true virga test, or with virga env create lab --secureboot"
	if !errors.Is(err, ErrSecureBoot) || err.Error() != want {
		t.Errorf("howToRecreate = %v, want %s", err, want)
	}

	for _, other := range []error{nil, errDeadline} {
		err = howToRecreate(other, "lab")
		if !errors.Is(err, other) || other != nil && err.Error() != other.Error() {
			t.Errorf("howToRecreate(%v) = %v, want it as it is", other, err)
		}
	}
}

func TestWaitAgentTimesOutWithTheConsole(t *testing.T) {
	shortWaits(t)

	// The tail of 40 is taken of the lines with something to read, the screens after them left out.
	console := "\x1b[2J\x1b[001;001Hfirst line\r\nthe last line\x1b[0m\r\n" + strings.Repeat("\x1b[2J\x1b[001;001H   \r\n", 40)
	m := &fakeMachine{name: "node-1", console: console}

	err := waitAgent(context.Background(), m)
	if err == nil || !strings.HasSuffix(err.Error(), "last lines:\nfirst line\nthe last line") || !strings.Contains(err.Error(), "node-1") {
		t.Fatalf("waitAgent = %q, want a timeout with the console's readable lines", err)
	}
}

func TestWaitAgentReturnsWhenReady(t *testing.T) {
	shortWaits(t)

	err := waitAgent(context.Background(), &fakeMachine{name: "node-1", ready: true})
	if err != nil {
		t.Fatalf("waitAgent: %v", err)
	}
}

func TestWaitInstalled(t *testing.T) {
	shortWaits(t)

	m := &fakeMachine{name: "node-1", journal: func(call int) string {
		if call < 3 {
			return "Installing IncusOS\n"
		}

		return "Installing IncusOS\nIncusOS was successfully installed\n"
	}}

	err := waitInstalled(context.Background(), m)
	if err != nil || m.calls != 3 {
		t.Fatalf("waitInstalled = %v after %d polls, want nil after 3", err, m.calls)
	}
}

func TestWaitInstalledFailsWhenTheMachineStops(t *testing.T) {
	shortWaits(t)

	m := &fakeMachine{name: "node-1", stopped: true, journal: func(int) string { return "" }}
	start := time.Now()

	err := waitInstalled(context.Background(), m)
	if err == nil || !strings.Contains(err.Error(), "node-1") {
		t.Fatalf("waitInstalled = %v, want an error naming node-1", err)
	}

	if time.Since(start) > 50*time.Millisecond {
		t.Fatalf("waitInstalled took %s to notice", time.Since(start))
	}
}

func TestWaitInstalledHonoursCancel(t *testing.T) {
	shortWaits(t)

	installDeadline = time.Minute
	m := &fakeMachine{name: "node-1", journal: func(int) string { return "Installing IncusOS\n" }}
	ctx, cancel := context.WithCancel(context.Background())

	time.AfterFunc(20*time.Millisecond, cancel)

	start := time.Now()

	err := waitInstalled(ctx, m)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("waitInstalled = %v, want context.Canceled", err)
	}

	if time.Since(start) > 120*time.Millisecond {
		t.Fatalf("waitInstalled took %s after the cancel", time.Since(start)-20*time.Millisecond)
	}
}

func TestReadyNamesNoNode(t *testing.T) {
	shortWaits(t)

	readyDeadline = 50 * time.Millisecond
	a, _ := testAPI(t, &fakeNode{routes: map[string]any{
		"/os/1.0": map[string]any{"environment": map[string]any{"os_version": "200", "system_is_ready": false}},
	}})
	m := &fakeMachine{name: "node-1", journal: func(int) string { return "incus-osd is starting\n" }}

	err := waitReady(context.Background(), m, a)
	if err == nil || strings.Contains(err.Error(), "node-1") || !strings.Contains(err.Error(), "incus-osd is starting") {
		t.Fatalf("waitReady = %v, want a timeout with the journal that doesn't name node-1", err)
	}
}

// linstor is a module that seeds incus-linstor on every node.
type linstor struct{ module.Module }

func (linstor) Seeds(*topology.Topology, string) module.Seeds {
	return module.Seeds{Applications: []string{"incus-linstor"}}
}

func TestSeedsTakeTheModulesApplications(t *testing.T) {
	e := &env.Env{Name: "lab", Topology: topology.Reference(), Subnet: netip.MustParsePrefix("10.0.0.0/24")}

	files, err := seeds(e, "node-1", "http://10.0.0.1/os", []module.Module{linstor{}})
	if err != nil {
		t.Fatalf("seeds: %v", err)
	}

	var got osseed.Applications

	err = yaml.Unmarshal(files["applications.yaml"], &got)
	if err != nil || !slices.Equal(got.Applications, []osseed.Application{{Name: "incus"}, {Name: "incus-linstor"}}) {
		t.Fatalf("applications.yaml lists %v, %v, want incus and then incus-linstor", got.Applications, err)
	}
}

func TestLastLines(t *testing.T) {
	if lastLines("a\nb\nc\n", 2) != "b\nc" || lastLines("a", 5) != "a" {
		t.Fatalf("lastLines = %q, %q", lastLines("a\nb\nc\n", 2), lastLines("a", 5))
	}
}
