package cluster_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	incus "github.com/lxc/incus/v7/client"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/internal/fake"
)

// execServer is a fake node and a connection to its project infra.
func execServer(t *testing.T) (*fake.Node, incus.InstanceServer) {
	t.Helper()

	node := fake.NewNode(t)
	node.AsRemote(t)

	srv, err := envTarget(t, []*fake.Node{node}).Incus(t.Context(), node.URL())
	if err != nil {
		t.Fatalf("the connection: %v", err)
	}

	return node, srv.UseProject("infra")
}

func TestExec(t *testing.T) {
	node, srv := execServer(t)

	var ran []string

	node.Exec("infra", "central", func(command []string) (int, string, string) {
		ran = command

		return 3, "out", "err"
	})

	var stdout, stderr bytes.Buffer

	code, err := cluster.Exec(t.Context(), srv, "central", []string{"ovn-appctl", "status"}, &stdout, &stderr)
	if err != nil || code != 3 || stdout.String() != "out" || stderr.String() != "err" {
		t.Errorf("Exec() = %d, %v with %q on stdout and %q on stderr, want 3 with out and err", code, err, stdout.String(), stderr.String())
	}

	if !slices.Equal(ran, []string{"ovn-appctl", "status"}) {
		t.Errorf("the instance ran %q", ran)
	}
}

func TestExecWhoseContextEnds(t *testing.T) {
	node, srv := execServer(t)
	ctx, cancel := context.WithCancel(t.Context())
	release := make(chan struct{})

	node.Exec("infra", "central", func([]string) (int, string, string) {
		cancel()
		<-release

		return 0, "late", "late"
	})

	var stdout, stderr bytes.Buffer

	_, err := cluster.Exec(ctx, srv, "central", []string{"sleep", "60"}, &stdout, &stderr)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Exec() = %v, want the context's error", err)
	}

	out, errOut := stdout.String(), stderr.String()

	close(release)
	// Nothing tells when the client has what the command wrote.
	time.Sleep(300 * time.Millisecond)

	if stdout.String() != out || stderr.String() != errOut {
		t.Errorf("after Exec() returned with %q and %q, its writers have %q and %q", out, errOut, stdout.String(), stderr.String())
	}
}

func TestExecInAStoppedInstance(t *testing.T) {
	node, srv := execServer(t)
	node.HandleFunc("/1.0/instances/central/exec", func(*http.Request) (int, any) { return http.StatusBadRequest, "Instance is not running" })

	var stdout, stderr bytes.Buffer

	_, err := cluster.Exec(t.Context(), srv, "central", []string{"true"}, &stdout, &stderr)
	if err == nil || err.Error() != "Instance is not running" {
		t.Errorf("Exec() = %v, want Incus's error", err)
	}
}
