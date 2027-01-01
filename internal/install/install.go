package install

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/release"
	"hosaka.cc/virga/internal/seed"
	"hosaka.cc/virga/internal/substrate"
	"hosaka.cc/virga/module"
)

const (
	secureBootMarker = "Unable to determine SecureBoot state"
	installedMarker  = "IncusOS was successfully installed"
	fallbackListen   = ":8445"
)

// Unexported variables so the unit tests can shorten them.
var (
	agentDeadline   = 5 * time.Minute
	installDeadline = 20 * time.Minute
	readyDeadline   = 15 * time.Minute
	stopGrace       = 120 * time.Second
	pollInterval    = 5 * time.Second
	readyInterval   = 10 * time.Second
)

var (
	// ErrSecureBoot means the machine's firmware has no Secure Boot, so IncusOS doesn't boot on it.
	ErrSecureBoot = errors.New("IncusOS needs Secure Boot, which this machine's UEFI firmware doesn't have")

	// ErrPin means an application isn't at the release the node is pinned to.
	ErrPin = errors.New("an application isn't at the pinned release")

	errDeadline = errors.New("deadline")
)

// Options are what an install needs besides the environment.
type Options struct {
	Store *release.Store

	// Log gets one line per node and step. nil discards.
	Log io.Writer

	// Wrap is the run's request log, given the transport of each node's IncusOS API. nil leaves it alone.
	Wrap func(http.RoundTripper) http.RoundTripper

	// Nodes are the nodes to install, every node of the topology when nil.
	Nodes []string

	// Modules are the run's modules, for their part in the seeds.
	Modules []module.Module
}

// Status is one read of a node's IncusOS API.
type Status struct {
	// Version is the running release, os_version.
	Version string

	Ready bool

	// Applications maps each application to its version.
	Applications map[string]string

	FallbackAddress string
	FallbackActive  bool
}

// machine is what steps 3, 4 and 6 need of a machine.
type machine interface {
	Name() string
	AgentReady() (bool, error)
	ConsoleLog() (string, error)
	Running() (bool, error)
	Exec(ctx context.Context, argv ...string) (string, error)
}

// Nodes installs the environment's release on o.Nodes, every node of its topology when nil, in parallel. One failure cancels the rest.
func Nodes(ctx context.Context, e *env.Env, o Options) error {
	_, err := o.Store.Ensure(ctx, e.Release)
	if err != nil {
		return err
	}

	iso, err := importImage(ctx, e, o.Store)
	if err != nil {
		return err
	}

	mirror, err := release.StartMirror(ctx, o.Store, e.Release, "", e.Gateway().String())
	if err != nil {
		return err
	}

	defer func() { _ = mirror.Close() }()

	log := &logger{w: o.Log}
	g, gctx := errgroup.WithContext(ctx)

	for _, node := range o.nodes(e) {
		g.Go(func() error {
			return installNode(gctx, e, node, iso, mirror.URL(), log, o)
		})
	}

	done := make(chan error, 1)

	go func() { done <- g.Wait() }()

	select {
	case err := <-done:
		return howToRecreate(err, e.Name)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// howToRecreate is err of an install on the environment name, with what gets past ErrSecureBoot, since the environment keeps its setting.
func howToRecreate(err error, name string) error {
	if !errors.Is(err, ErrSecureBoot) {
		return err
	}

	return fmt.Errorf("%w. Delete the environment with virga env delete %s, then create it again with VIRGA_SECUREBOOT=true virga test, or with virga env create %s --secureboot", err, name, name)
}

// nodes are the nodes o installs.
func (o Options) nodes(e *env.Env) []string {
	if o.Nodes != nil {
		return o.Nodes
	}

	nodes := make([]string, 0, len(e.Topology.Nodes))
	for _, n := range e.Topology.Nodes {
		nodes = append(nodes, n.Name)
	}

	return nodes
}

// importImage imports the release's install ISO into the environment once, shared by every node.
func importImage(ctx context.Context, e *env.Env, store *release.Store) (string, error) {
	volume := "incusos-" + e.Release

	has, err := e.Project.HasVolume(e.Settings.Pool, volume)
	if err != nil || has {
		return volume, err
	}

	path, err := store.ISO(ctx, e.Release)
	if err != nil {
		return "", err
	}

	f, err := os.Open(path)
	if err != nil {
		return "", err
	}

	defer f.Close()

	return volume, e.Project.ImportISO(e.Settings.Pool, volume, f)
}

func installNode(ctx context.Context, e *env.Env, node, iso, mirrorURL string, log *logger, o Options) error {
	m := e.Machine(node)
	seedVolume := "seed-" + node

	log.step(node, 1, "restoring the empty snapshot of its system")

	err := m.Stop(ctx, 0)
	if err != nil {
		return err
	}

	// The drives stay as they are: a layer's restore brought them back, and a reinstall keeps them.
	err = m.RestoreSystem(env.EmptySnapshot)
	if err != nil {
		return err
	}

	log.step(node, 2, "attaching the install and seed images and starting")

	files, err := seeds(e, node, mirrorURL, o.Modules)
	if err != nil {
		return err
	}

	err = attachMedia(e, m, node, iso, seedVolume, files)
	if err != nil {
		return err
	}

	err = m.Start(ctx)
	if err != nil {
		return err
	}

	err = installed(ctx, m, log)
	if err != nil {
		return err
	}

	log.step(node, 5, "detaching the images and starting from disk")

	err = firstBoot(ctx, e, m, seedVolume)
	if err != nil {
		return err
	}

	log.step(node, 6, "waiting until the node is ready")

	a, err := newNodeAPI(e.NodeAddress(node).Addr(), e.ClientCertificate, e.ClientKey, o.Wrap)
	if err != nil {
		return err
	}

	err = waitReady(ctx, m, a)
	if err != nil {
		return fmt.Errorf("%s: %w", node, err)
	}

	log.step(node, 7, "checking the applications against the pin")

	err = checkPin(ctx, a, node, e.Release)
	if err != nil {
		return err
	}

	log.step(node, 8, "fixing the fallback listener's port")

	err = a.fixFallbackPort(ctx, fallbackListen)
	if err != nil {
		return fmt.Errorf("%s: %w", node, err)
	}

	log.step(node, 8, "installed")

	return nil
}

// Interface is the name of the network interface that node of e is installed with under modules.
func Interface(e *env.Env, node string, modules []module.Module) (string, error) {
	return seed.Interface(node, module.SeedsOf(modules, e.Topology, node).Interfaces)
}

// seeds are the node's seed files, file name to YAML, with the modules' part in them.
func seeds(e *env.Env, node, mirrorURL string, modules []module.Module) (map[string][]byte, error) {
	added := module.SeedsOf(modules, e.Topology, node)

	name, err := seed.Interface(node, added.Interfaces)
	if err != nil {
		return nil, err
	}

	files, err := seed.Files(seed.Node{
		Name:              node,
		Domain:            e.Topology.Domain,
		Timezone:          e.Topology.Timezone,
		Interface:         name,
		MAC:               e.MAC(node),
		Address:           e.NodeAddress(node),
		Gateway:           e.Gateway(),
		ClientCertificate: string(e.ClientCertificate),
		MirrorURL:         mirrorURL,
		Applications:      append([]string{"incus"}, added.Applications...),
	})
	if err != nil {
		return nil, fmt.Errorf("%s: seeds: %w", node, err)
	}

	return files, nil
}

func attachMedia(e *env.Env, m *substrate.Machine, node, iso, seedVolume string, files map[string][]byte) error {
	var img bytes.Buffer

	err := seed.Image(&img, files)
	if err != nil {
		return fmt.Errorf("%s: seed image: %w", node, err)
	}

	pool := e.Settings.Pool

	// A seed volume left by an earlier attempt is replaced.
	err = e.Project.DeleteVolume(pool, seedVolume)
	if err != nil {
		return err
	}

	err = e.Project.ImportISO(pool, seedVolume, &img)
	if err != nil {
		return err
	}

	err = m.AttachISO("install", pool, iso, 10)
	if err != nil {
		return err
	}

	return m.AttachISO("seed", pool, seedVolume, 0)
}

func firstBoot(ctx context.Context, e *env.Env, m *substrate.Machine, seedVolume string) error {
	err := ctx.Err()
	if err != nil {
		return err
	}

	err = m.Stop(ctx, stopGrace)
	if err != nil {
		return err
	}

	for _, device := range []string{"install", "seed"} {
		err := m.Detach(device)
		if err != nil {
			return err
		}
	}

	err = e.Project.DeleteVolume(e.Settings.Pool, seedVolume)
	if err != nil {
		return err
	}

	return m.Start(ctx)
}

func checkPin(ctx context.Context, a *nodeAPI, node, version string) error {
	apps, err := a.applications(ctx)
	if err != nil {
		return fmt.Errorf("%s: %w", node, err)
	}

	for app, v := range apps {
		if v != version {
			return fmt.Errorf("%s: %w: %s is at %s, the node is pinned to %s. Upstream may have changed how a node picks an application's version, so try a newer Virga", node, ErrPin, app, v, version)
		}
	}

	return nil
}

// Ready waits until a node answers on its IncusOS API and reports system_is_ready, step 6 of an install, with each request through wrap when it isn't nil.
func Ready(ctx context.Context, e *env.Env, node string, wrap func(http.RoundTripper) http.RoundTripper) error {
	a, err := newNodeAPI(e.NodeAddress(node).Addr(), e.ClientCertificate, e.ClientKey, wrap)
	if err != nil {
		return err
	}

	return waitReady(ctx, e.Machine(node), a)
}

// waitReady polls a until m's node reports system_is_ready, and on the deadline names the last answer and m's incus-osd journal.
func waitReady(ctx context.Context, m machine, a *nodeAPI) error {
	var last error

	err := poll(ctx, readyInterval, readyDeadline, func(ctx context.Context) (bool, error) {
		_, ready, err := a.system(ctx)
		last = err

		return ready, nil
	})
	if errors.Is(err, errDeadline) {
		journal, _ := m.Exec(ctx, journalCommand...)

		return fmt.Errorf("not ready within %s, the last answer: %v. The incus-osd journal's last lines:\n%s", readyDeadline, last, lastLines(journal, 20))
	}

	return err
}

// NodeStatus is one read of a node's IncusOS API.
func NodeStatus(ctx context.Context, e *env.Env, node string) (Status, error) {
	a, err := newNodeAPI(e.NodeAddress(node).Addr(), e.ClientCertificate, e.ClientKey, nil)
	if err != nil {
		return Status{}, err
	}

	var st Status

	st.Version, st.Ready, err = a.system(ctx)
	if err != nil {
		return Status{}, fmt.Errorf("%s: %w", node, err)
	}

	st.Applications, err = a.applications(ctx)
	if err != nil {
		return Status{}, fmt.Errorf("%s: %w", node, err)
	}

	f, err := a.fallback(ctx)
	if err != nil {
		return Status{}, fmt.Errorf("%s: %w", node, err)
	}

	st.FallbackAddress, st.FallbackActive = f.Config.ListenAddress, f.State.Active

	return st, nil
}

var journalCommand = []string{"journalctl", "-b", "-u", "incus-osd", "-o", "cat"}

// Installed waits until IncusOS is installed on m, which has booted an install medium, steps 3 and 4 of an install.
func Installed(ctx context.Context, m *substrate.Machine) error {
	return installed(ctx, m, &logger{})
}

func installed(ctx context.Context, m machine, log *logger) error {
	log.step(m.Name(), 3, "waiting for the agent")

	err := waitAgent(ctx, m)
	if err != nil {
		return err
	}

	log.step(m.Name(), 4, "waiting for the install")

	return waitInstalled(ctx, m)
}

// waitAgent waits for the agent, step 3, and fails at once when the console shows the firmware has no Secure Boot state.
func waitAgent(ctx context.Context, m machine) error {
	var console string

	err := poll(ctx, pollInterval, agentDeadline, func(context.Context) (bool, error) {
		log, err := m.ConsoleLog()
		if err == nil {
			console = log
		}

		if strings.Contains(console, secureBootMarker) {
			return false, fmt.Errorf("%s: %w", m.Name(), ErrSecureBoot)
		}

		return m.AgentReady()
	})
	if errors.Is(err, errDeadline) {
		return fmt.Errorf("%s: the agent didn't come up within %s. The console's last lines:\n%s", m.Name(), agentDeadline, lastLines(strings.Join(substrate.ReadableLines(console), "\n"), 40))
	}

	return err
}

// waitInstalled waits for the installer to report success in the incus-osd journal, step 4.
func waitInstalled(ctx context.Context, m machine) error {
	var journal string

	err := poll(ctx, pollInterval, installDeadline, func(ctx context.Context) (bool, error) {
		running, err := m.Running()
		if err != nil {
			return false, err
		}

		if !running {
			return false, fmt.Errorf("%s stopped before IncusOS was installed. The incus-osd journal's last lines:\n%s", m.Name(), lastLines(journal, 20))
		}

		out, err := m.Exec(ctx, journalCommand...)
		if err != nil {
			return false, nil
		}

		journal = out

		return strings.Contains(out, installedMarker), nil
	})
	if errors.Is(err, errDeadline) {
		return fmt.Errorf("%s: IncusOS wasn't installed within %s. The incus-osd journal's last lines:\n%s", m.Name(), installDeadline, lastLines(journal, 20))
	}

	return err
}

// poll calls check every interval until it is done or fails. It returns errDeadline after deadline and the cause when ctx ends.
func poll(ctx context.Context, interval, deadline time.Duration, check func(context.Context) (bool, error)) error {
	ctx, cancel := context.WithTimeoutCause(ctx, deadline, errDeadline)
	defer cancel()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		done, err := check(ctx)
		if err != nil || done {
			return err
		}

		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-ticker.C:
		}
	}
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}

	return strings.Join(lines, "\n")
}

// logger writes one line per node and step from many goroutines.
type logger struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *logger) step(node string, step int, what string) {
	if l.w == nil {
		return
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	_, _ = fmt.Fprintf(l.w, "%s: step %d, %s\n", node, step, what)
}
