package probe

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/module"
)

func TestExecFailsWithinItsDeadline(t *testing.T) {
	deadline := execDeadline
	execDeadline = 200 * time.Millisecond

	t.Cleanup(func() { execDeadline = deadline })

	node := fake.NewNode(t)
	node.Handle("/1.0", api.Server{ServerUntrusted: api.ServerUntrusted{Auth: "trusted"}})
	node.HandleFunc("/1.0/instances/virga-probe-node-1/exec", func(r *http.Request) (int, any) {
		<-r.Context().Done()

		return http.StatusServiceUnavailable, "gone"
	})

	cert, key := fake.ClientCertificate(t)
	target := &module.Target{Name: "lab", Virtual: true, ClientCertificate: cert, ClientKey: key, Insecure: true}
	p := &Probe{Node: "node-1", Instance: "virga-probe-node-1", target: target, url: node.URL()}

	start := time.Now()
	_, err := p.exec(t.Context(), "read", marker)

	took := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "node-1") || !strings.Contains(err.Error(), "no answer within 200ms") || took >= 5*time.Second {
		t.Fatalf("exec on a member that never answers = %v after %s, want no answer within 200ms from node-1", err, took)
	}
}

func TestWholeRefusesOutputCutShort(t *testing.T) {
	got, err := whole("abc" + trailer)
	if err != nil || got != "abc" {
		t.Errorf("whole(abc and the trailer) = %q, %v, want \"abc\"", got, err)
	}

	for stdout, want := range map[string]string{"ab": "cut short after 2 bytes", "": "cut short after 0 bytes"} {
		_, err = whole(stdout)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("whole(%q) = %v, want an error that says it was %s", stdout, err, want)
		}
	}
}
