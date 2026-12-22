package incusos_test

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

// nodeRequest is a request to a node by its IncusOS API, PowerOff or RestartIncus.
type nodeRequest func(ctx context.Context, a *plan.Action, c *model.Cluster, node string) error

// requireOnePost fails unless do sends node-1 exactly one POST of path, without a body, after a GET /os/1.0.
func requireOnePost(t *testing.T, do nodeRequest, path string) {
	t.Helper()

	node := fake.NewNode(t)
	answerRoot(node)
	node.HandleFunc(path, func(*http.Request) (int, any) { return http.StatusOK, nil })

	a, _ := action(newTarget(t, false))

	err := do(t.Context(), a, at(installed(), node), "node-1")

	want := []string{"GET /os/1.0", "POST " + path}
	if err != nil || !slices.Equal(node.Requests(), want) || len(node.Bodies(path)) != 0 {
		t.Fatalf("got %v, the node saw %v with the bodies %q, want nil after %v without a body", err, node.Requests(), node.Bodies(path), want)
	}
}

func TestPowerOff(t *testing.T) {
	requireOnePost(t, incusos.PowerOff, "/os/1.0/system/:poweroff")

	node := fake.NewNode(t)
	answerRoot(node)
	answer(node, "/os/1.0/system/:poweroff", http.StatusInternalServerError, "boom")

	a, _ := action(newTarget(t, false))
	c := at(installed(), node)

	err := incusos.PowerOff(t.Context(), a, c, "node-1")
	if err == nil || !strings.Contains(err.Error(), "boom") || !plan.IsFinal(err) {
		t.Fatalf("PowerOff answered 500 boom = %v, want a final error with boom", err)
	}

	node.Stop()

	err = incusos.PowerOff(t.Context(), a, c, "node-1")
	if err == nil || plan.IsFinal(err) {
		t.Fatalf("PowerOff of a node that doesn't answer = %v, want an error that isn't final", err)
	}
}

func TestRestartIncus(t *testing.T) {
	requireOnePost(t, incusos.RestartIncus, "/os/1.0/applications/incus/:restart")
}

func TestJournalOfANode(t *testing.T) {
	node := fake.NewNode(t)
	node.Handle("/os/1.0/debug/log", []map[string]string{{"MESSAGE": "a", "PRIORITY": "6"}, {"MESSAGE": "b", "PRIORITY": "3"}})

	a, _ := action(newTarget(t, false))

	got, err := incusos.Journal(t.Context(), a, at(installed(), node), "node-1", "incus", 50)
	if err != nil || !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("Journal = %v, %v, want [a b]", got, err)
	}

	want := []string{"GET /os/1.0/debug/log?boot=0&entries=50&unit=incus"}
	if !slices.Equal(node.Requests(), want) {
		t.Fatalf("the node saw %v, want %v", node.Requests(), want)
	}
}

func TestBootsAnother(t *testing.T) {
	cases := []struct {
		release, next, unread string
		want                  string // "" when it boots no other
	}{
		{"A", "B", "", "B"},
		{"A", "A", "", ""},
		{"A", "", "", ""},
		{"A", "B", "connection refused", ""},
	}

	for _, tc := range cases {
		c := installed()
		incusos.From(c).Nodes["node-1"] = incusos.Node{Release: tc.release, NextRelease: tc.next, Unread: tc.unread}

		next, ok := incusos.BootsAnother(c, "node-1")
		if next != tc.want || ok != (tc.want != "") {
			t.Fatalf("BootsAnother of %+v = %q, %v, want %q", tc, next, ok, tc.want)
		}
	}

	next, ok := incusos.BootsAnother(installed(), "node-2")
	if ok || next != "" {
		t.Fatalf("BootsAnother of a node not in the model = %q, %v, want false", next, ok)
	}
}

func TestStaged(t *testing.T) {
	cases := []struct {
		release, next, unread string
		want                  string
	}{
		{"A", "", "", "A"},
		{"A", "B", "", "B"},
		{"A", "B", "connection refused", ""},
	}

	for _, tc := range cases {
		c := installed()
		incusos.From(c).Nodes["node-1"] = incusos.Node{Release: tc.release, NextRelease: tc.next, Unread: tc.unread}

		got := incusos.Staged(c, "node-1")
		if got != tc.want {
			t.Fatalf("Staged of %+v = %q, want %q", tc, got, tc.want)
		}
	}
}
