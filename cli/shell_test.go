package cli_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"
	incustls "github.com/lxc/incus/v7/shared/tls"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

func TestShellRefusesWithoutATerminal(t *testing.T) {
	host := fake.NewNode(t)
	clientConfig(t, "remotes:\n  virga:\n    addr: "+host.URL()+"\n", map[string]string{"virga": host.Certificate()})

	code, _, stderr := virga(t, "env", "shell", "lab")
	if code != 2 || !strings.Contains(stderr, "-- <command>") {
		t.Fatalf("env shell lab on a stdin that isn't a terminal = %d, %q, want 2 naming -- <command>", code, stderr)
	}

	if len(host.Requests()) != 0 {
		t.Fatalf("the host saw %v, want nothing", host.Requests())
	}
}

func TestShellHelpSaysContinueRunsOutside(t *testing.T) {
	code, stdout, stderr := virga(t, "env", "shell", "--help")
	if code != 0 || !strings.Contains(stdout, "virga env continue") || !strings.Contains(stdout, "outside") {
		t.Fatalf("env shell --help = %d, %q, %q, want 0 and that virga env continue runs outside it", code, stdout, stderr)
	}
}

// runShell runs command as env shell does on the node at addr, and returns its exit code. SIGINT comes twice and SIGHUP once as it removes the configuration. stop lets go of the signals that cancel ctx.
func runShell(ctx context.Context, stop func(), addr string, command []string) int {
	cert, key, err := incustls.GenerateMemCert(true, false)
	if err != nil {
		panic(err)
	}

	cli.SetRemoveConfig(func(dir string) error {
		_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
		<-ctx.Done()
		stop()

		// Only the shell holds these.
		_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
		_ = syscall.Kill(os.Getpid(), syscall.SIGHUP)

		removed := os.RemoveAll(dir)

		// One that is delivered only now would come after the shell let go of its signals.
		signal.Notify(make(chan os.Signal, 1), syscall.SIGINT, syscall.SIGHUP)

		return removed
	})

	target := &module.Target{Name: "lab", Addresses: map[string]string{"node-1": addr}, ClientCertificate: string(cert), ClientKey: string(key), Insecure: true}

	code, err := cli.ShellOn(ctx, os.Stdout, "lab", target, model.New(), command)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "Error: %v\n", err)
	}

	return code
}

// shellServer is node's answer to GET /1.0, which a client configuration is written from.
func shellServer(node *fake.Node) api.Server {
	s := api.Server{}
	s.Auth = "trusted"
	s.Environment.Certificate = node.Certificate()

	return s
}

// configurations are the client configurations in the directory tmp.
func configurations(t *testing.T, tmp string) []string {
	t.Helper()

	dirs, err := filepath.Glob(filepath.Join(tmp, "virga-incus-*"))
	if err != nil {
		t.Fatalf("Glob: %v", err)
	}

	return dirs
}

func TestShellInterruptedWhileItsConfigurationIsWritten(t *testing.T) {
	node := fake.NewNode(t)
	tmp := t.TempDir()
	marker := filepath.Join(t.TempDir(), "marker")

	child := process(t, []string{shellEnv + "=" + node.Addr(), "TMPDIR=" + tmp}, testBinary(t), "touch", marker)
	running := make(chan struct{})

	var stderr bytes.Buffer

	child.Stderr = &stderr

	node.HandleFunc("/1.0", func(r *http.Request) (int, any) {
		<-running

		// SIGQUIT crashes a shell that doesn't hold it. SIGINT cancels its context either way.
		_ = child.Process.Signal(syscall.SIGQUIT)
		_ = child.Process.Signal(os.Interrupt)

		// The client gives the request up once SIGINT is there.
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}

		return http.StatusOK, shellServer(node)
	})

	err := child.Start()
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	close(running)

	// Its state says how it ended.
	_ = child.Wait()

	// A crash exits with 2 as well, so what it prints has to say it was refused.
	refused := child.ProcessState.ExitCode() == 2 && strings.Contains(stderr.String(), "interrupted before the shell started")

	_, err = os.Stat(marker)
	if !refused || !os.IsNotExist(err) || len(configurations(t, tmp)) != 0 {
		t.Fatalf("the interrupted shell ended with %v, the marker's error is %v, %v are left and it printed\n%s\nwant exit code 2, no marker, nothing left and that it was interrupted before the shell started", child.ProcessState, err, configurations(t, tmp), stderr.String())
	}
}

func TestShellNeverStartsOnceItsRunIsCancelled(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)

	marker := filepath.Join(t.TempDir(), "marker")
	cert, key := fake.ClientCertificate(t)

	// The configuration of a target with entries takes no request, so it's written though ctx is cancelled.
	target := &module.Target{Name: "lab", Entries: []string{"https://10.0.0.1:8443"}, ClientCertificate: cert, ClientKey: key}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	code, err := cli.ShellOn(ctx, os.Stdout, "lab", target, model.New(), []string{"touch", marker})

	_, missing := os.Stat(marker)
	if code != 2 || err == nil || !os.IsNotExist(missing) || len(configurations(t, tmp)) != 0 {
		t.Fatalf("ShellOn cancelled = %d, %v, the marker's error is %v and %v are left, want 2, no marker and nothing left", code, err, missing, configurations(t, tmp))
	}
}

func TestShellHoldsItsSignalsUntilTheConfigurationIsGone(t *testing.T) {
	node := fake.NewNode(t)
	node.Handle("/1.0", shellServer(node))

	tmp := t.TempDir()
	child := process(t, []string{shellEnv + "=" + node.Addr(), "TMPDIR=" + tmp}, testBinary(t), "sh", "-c", "exit 7")

	// Its state says how it ended.
	out, _ := child.CombinedOutput()

	if child.ProcessState.ExitCode() != 7 || len(configurations(t, tmp)) != 0 {
		t.Fatalf("the shell interrupted while it removes its configuration ended with %v, %q and %v are left, want the command's exit code 7 and nothing left", child.ProcessState, out, configurations(t, tmp))
	}
}

func TestShellSaysWhatIncusReaches(t *testing.T) {
	t.Setenv("SHELL", "true")
	t.Setenv("TMPDIR", t.TempDir())

	node := fake.NewNode(t)
	node.Handle("/1.0", shellServer(node))

	cert, key := fake.ClientCertificate(t)
	target := &module.Target{Name: "lab", Addresses: map[string]string{"node-1": node.Addr()}, ClientCertificate: cert, ClientKey: key, Insecure: true}

	const line = "incus in this shell reaches the virtual cluster in this environment. Try incus list, and exit to leave\n"

	for want, command := range map[string][]string{line: nil, "": {"true"}} {
		out := &bytes.Buffer{}

		code, err := cli.ShellOn(t.Context(), out, "lab", target, model.New(), command)
		if err != nil || code != 0 || out.String() != want {
			t.Errorf("the shell of %q = %d, %v, %q, want 0 and %q", command, code, err, out, want)
		}
	}
}
