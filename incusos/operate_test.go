package incusos_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/test/hooked"
)

// lab is a cluster of three fakes that do what an evacuation, a restore, a reboot and a removal ask of them. A field is set before a run, or by listed, evacuated and printed, which are called one at a time.
type lab struct {
	nodes     []*fake.Node
	hooks     []module.Module // that a run has beside incusos and cluster
	target    func() *module.Target
	state     string
	mu        sync.Mutex
	status    map[string]string // of each member
	booted    map[string]time.Time
	listed    func() bool // whether the member that is asked gives the list of the members
	evacuated func()      // as node-2's evacuation ends
	printed   func(line string)
}

// Write gives printed what a run prints, a line at a time.
func (l *lab) Write(line []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.printed(strings.TrimSuffix(string(line), "\n"))

	return len(line), nil
}

// newLab is a lab whose target is an environment's or, with remote, the real cluster's behind the remote home.
func newLab(t *testing.T, remote bool) *lab {
	t.Helper()

	l := &lab{
		nodes:     fake.NewCluster(t, 3),
		state:     t.TempDir(),
		status:    map[string]string{},
		booted:    map[string]time.Time{},
		listed:    func() bool { return true },
		evacuated: func() {},
		printed:   func(string) {},
	}

	cert, key := fake.ClientCertificate(t)
	l.target = func() *module.Target {
		target := &module.Target{Name: "test", Virtual: true, Insecure: true, ID: "env:test:1", Addresses: map[string]string{}, ClientCertificate: cert, ClientKey: key}
		if remote {
			target = &module.Target{Name: "home", ServerCertificate: l.nodes[0].Certificate(), ClientCertificate: cert, ClientKey: key}
		}

		for i, n := range l.nodes {
			if remote {
				target.Entries = append(target.Entries, n.URL())
			} else {
				target.Addresses[l.name(i)] = n.Addr()
			}
		}

		return target
	}

	for i := range l.nodes {
		l.status[l.name(i)], l.booted[l.name(i)] = "Online", time.Now().Add(-time.Hour)
	}

	for i := range l.nodes {
		l.serve(t, i)
	}

	return l
}

func (l *lab) name(i int) string {
	return fmt.Sprintf("node-%d", i+1)
}

// serve makes node i answer as a member.
func (l *lab) serve(t *testing.T, i int) {
	t.Helper()

	n := l.nodes[i]

	root := incusRoot(l.name(i))
	root.APIExtensions = append(root.APIExtensions, "instance_all_projects", "storage", "storage_volumes_all_projects")
	root.Environment.CertificateFingerprint = "f1"

	n.Handle("/1.0", root)
	n.Handle("/1.0/instances", []api.Instance{})
	n.Handle("/1.0/certificates", []api.Certificate{})
	n.Handle("/1.0/storage-pools", []string{})
	n.HandleFunc("/1.0/cluster/members", func(*http.Request) (int, any) {
		l.mu.Lock()
		defer l.mu.Unlock()

		if !l.listed() {
			return http.StatusServiceUnavailable, "RAFT cluster is unavailable"
		}

		var members []api.ClusterMember

		for m := range l.nodes {
			if l.status[l.name(m)] != "" {
				members = append(members, l.member(m))
			}
		}

		return http.StatusOK, members
	})

	for m := range l.nodes {
		n.HandleFunc("/1.0/cluster/members/"+l.name(m), func(r *http.Request) (int, any) {
			l.mu.Lock()
			defer l.mu.Unlock()

			if r.Method == http.MethodDelete {
				delete(l.status, l.name(m))
			}

			return http.StatusOK, l.member(m)
		})
	}

	n.HandleFunc("/1.0/cluster/members/node-2/state", func(r *http.Request) (int, any) {
		var post api.ClusterMemberStatePost

		err := json.NewDecoder(r.Body).Decode(&post)
		if err != nil {
			return http.StatusBadRequest, err.Error()
		}

		return http.StatusAccepted, api.Operation{ID: post.Action, Class: api.OperationClassTask, Status: api.Running.String(), StatusCode: api.Running}
	})

	for action, status := range map[string]string{"evacuate": "Evacuated", "restore": "Online"} {
		n.HandleFunc("/1.0/operations/"+action+"/wait", func(*http.Request) (int, any) {
			l.mu.Lock()
			defer l.mu.Unlock()

			l.status["node-2"] = status
			if action == "evacuate" {
				l.evacuated()
			}

			return http.StatusOK, api.Operation{ID: action, Class: api.OperationClassTask, Status: api.Success.String(), StatusCode: api.Success}
		})
	}

	for path, metadata := range installedAPI(t, l.target()) {
		n.HandleFunc(path, func(r *http.Request) (int, any) { return l.incusOS(i, r, metadata) })
	}

	n.HandleFunc("/os/1.0/system/:reboot", func(*http.Request) (int, any) {
		l.mu.Lock()
		defer l.mu.Unlock()

		l.booted[l.name(i)] = time.Now()

		return http.StatusOK, nil
	})
}

// member is node i as the list has it.
func (l *lab) member(i int) api.ClusterMember {
	m := api.ClusterMember{ServerName: l.name(i), URL: l.nodes[i].URL(), Status: l.status[l.name(i)], Message: "as the lab has it"}
	m.Roles = []string{"database"}

	return m
}

// incusOS is what node i answers r with, or the member it passes r on to: metadata, and at the root since when that one is up.
func (l *lab) incusOS(i int, r *http.Request, metadata any) (int, any) {
	l.mu.Lock()
	defer l.mu.Unlock()

	name := l.name(i)

	target := r.URL.Query().Get("target")
	if target != "" {
		name = target
	}

	if l.status[name] == "Offline" {
		return http.StatusServiceUnavailable, "Cluster member \"" + name + "\" is offline"
	}

	if r.URL.Path == "/os/1.0" {
		return http.StatusOK, map[string]any{"environment": map[string]any{
			"os_version": release, "system_is_ready": true, "uptime": int(time.Since(l.booted[name]).Seconds()),
		}}
	}

	return http.StatusOK, metadata
}

// lose takes node i down for good. The caller holds mu.
func (l *lab) lose(i int) {
	l.status[l.name(i)] = "Offline"

	go l.nodes[i].Stop() // it waits for the requests under way
}

// operate runs the operation name as intent has it, or goes on with the operation resume, and is its run and its error.
func (l *lab) operate(t *testing.T, name string, intent op.Intent, resume string) (*runtime.Run, error) {
	t.Helper()

	r, err := runtime.Start(runtime.Options{StateDir: l.state, Out: io.MultiWriter(t.Output(), l), Target: l.target(), Modules: append([]module.Module{incusos.Module{}, cluster.Module{}}, l.hooks...)})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	err = r.Operate(t.Context(), runtime.Request{Name: name, Intent: intent, Yes: true, Resume: resume})

	closed := r.Close()
	if closed != nil {
		t.Fatalf("Close: %v", closed)
	}

	return r, err
}

// reboot reboots node-2, or goes on with the operation resume.
func (l *lab) reboot(t *testing.T, resume string) (*runtime.Run, error) {
	t.Helper()

	return l.operate(t, "incusos.reboot", incusos.Reboot.With(incusos.RebootArgs{Member: "node-2"}), resume)
}

// rebootsAsked are the requests of a reboot any of the fakes saw.
func (l *lab) rebootsAsked() []string {
	return slices.DeleteFunc(requestsOf(l.nodes), func(r string) bool { return !strings.Contains(r, ":reboot") })
}

func TestARebootIsNotSentWhenTheListIsUnread(t *testing.T) {
	const stopped = "wait every member but node-2 is still up: "

	for name, remote := range map[string]bool{"an environment": false, "a real cluster": true} {
		t.Run(name, func(t *testing.T) {
			incusos.ShortenReboot(t, time.Second)

			l := newLab(t, remote)

			// Once a member listed node-2 as Evacuated, which ends that step, none gives the list.
			l.listed = func() bool {
				listed := l.status["node-2"] != "Evacuated"
				if !listed {
					l.listed = func() bool { return false }
				}

				return true
			}

			r, err := l.reboot(t, "")
			if !errors.Is(err, runtime.ErrTimeout) || !strings.Contains(err.Error(), stopped) || !strings.Contains(err.Error(), "the cluster gives no list of its members") {
				t.Fatalf("a reboot whose list is lost once node-2 is Evacuated = %v, want the wait after the evacuation run out for the list", err)
			}

			if len(l.rebootsAsked()) > 0 {
				t.Fatalf("the fakes saw %q, want no reboot", l.rebootsAsked())
			}

			const goesOn = "node-2 may still be Evacuated. Once the other members are back, go on with virga operation resume. When one of them is lost for good, run virga operation abandon, then incus cluster restore <remote>:node-2, then virga cluster remove <lost member>. Operation "
			if !strings.Contains(err.Error(), goesOn+r.ID+" is unfinished.") {
				t.Errorf("the stop says %q, want %q in it", err, goesOn)
			}

			_, err = l.reboot(t, r.ID)
			if !errors.Is(err, runtime.ErrRefused) || !strings.Contains(err.Error(), strings.TrimSuffix(goesOn, ". Operation ")) || len(l.rebootsAsked()) > 0 {
				t.Fatalf("its resume while the list is unread = %v after %q, want it refused with %q and no reboot", err, l.rebootsAsked(), goesOn)
			}

			l.listed = func() bool { return true }

			_, err = l.reboot(t, r.ID)
			if err != nil || len(l.rebootsAsked()) != 1 || l.status["node-2"] != "Online" {
				t.Fatalf("its resume with the list back = %v after %q, node-2 %s, want it done with one reboot and node-2 Online", err, l.rebootsAsked(), l.status["node-2"])
			}
		})
	}
}

func TestTheClusterReachesAMemberThatIsBack(t *testing.T) {
	l := newLab(t, false)

	var asked, askedBeforeHook atomic.Int32

	// What node-1 answers as it passes a request to a member that just booted.
	answers := []struct {
		status int
		text   string
	}{
		{http.StatusServiceUnavailable, `Cluster member "node-2" is offline`},
		{http.StatusInternalServerError, "Missing event connection with target cluster member"},
	}

	l.nodes[0].HandleFunc("/1.0", func(r *http.Request) (int, any) {
		if r.URL.Query().Get("target") == "node-2" {
			n := int(asked.Add(1))
			if n <= len(answers) {
				return answers[n-1].status, answers[n-1].text
			}
		}

		root := incusRoot("node-1")
		root.APIExtensions = append(root.APIExtensions, "instance_all_projects", "storage", "storage_volumes_all_projects")
		root.Environment.CertificateFingerprint = "f1"

		return http.StatusOK, root
	})

	l.hooks = []module.Module{hooked.Module{Label: "a", OnDo: func(_ context.Context, moment string) error {
		if moment == "after reboot node-2" {
			askedBeforeHook.Store(asked.Load())
		}

		return nil
	}}}

	_, err := l.reboot(t, "")
	if err != nil || askedBeforeHook.Load() != 3 {
		t.Errorf("a reboot whose member is reached on the third ask = %v, and the hook's step after it ran after %d asks, want nil and 3", err, askedBeforeHook.Load())
	}
}

// readmitter readmits the member after its reboot, as a module does whose instance there has to run before the others.
type readmitter struct{ hooked.Module }

func (r readmitter) AfterReboot(p *plan.Plan, c *model.Cluster, a incusos.RebootArgs) {
	p.Step(incusos.ReadmitStep(c, a.Member))
	r.Module.AfterReboot(p, c, a)
}

func TestReadmit(t *testing.T) {
	l := newLab(t, false)
	failure := errors.New("not in sync")

	l.hooks = []module.Module{readmitter{hooked.Module{Label: "a", OnDo: func(_ context.Context, moment string) error {
		if moment == "after the restore of node-2" {
			return failure
		}

		return nil
	}}}}

	r, err := l.reboot(t, "")
	requireFails(t, err, "step a after the restore of node-2: not in sync")

	sent := []string{"evacuate", "restore skip", "restore"}
	requireNames(t, "member state changes", memberStates(t, l.nodes), sent)

	failure = nil

	_, err = l.reboot(t, r.ID)
	requireHolds(t, "the resume", err)
	requireNames(t, "member state changes once it is resumed", memberStates(t, l.nodes), sent)
}

func TestARebootNeedsTheListRightBefore(t *testing.T) {
	for name, remote := range map[string]bool{"an environment": false, "a real cluster": true} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t, remote)
			l.printed = func(line string) {
				if line == "wait every member but node-2 is still up: done" {
					l.listed = func() bool { return false }
				}
			}

			_, err := l.reboot(t, "")
			if err == nil || !strings.Contains(err.Error(), "step reboot node-2: the cluster gives no list of its members") || len(l.rebootsAsked()) > 0 {
				t.Fatalf("a reboot whose list is lost right before it = %v after %q, want its step failed for the list and no reboot", err, l.rebootsAsked())
			}
		})
	}
}

func TestTheWayOutOfAStoppedRebootWorks(t *testing.T) {
	t.Run("of a member it evacuated", func(t *testing.T) {
		l := newLab(t, false)
		l.evacuated = func() { l.lose(2) }

		requireTheWayOut(t, l)
	})

	t.Run("of a member that was Evacuated before", func(t *testing.T) {
		l := newLab(t, false)
		l.status["node-2"] = "Evacuated"
		l.printed = func(line string) {
			if line == "step evacuate node-2: done already" {
				l.lose(2)
			}
		}

		requireTheWayOut(t, l)
	})
}

// requireTheWayOut reboots node-2, which loses node-3 once node-2 is Evacuated, and takes the way out that the stop names, up to the removal of node-3.
func requireTheWayOut(t *testing.T, l *lab) {
	t.Helper()

	incusos.ShortenReboot(t, time.Second)

	r, err := l.reboot(t, "")
	if !errors.Is(err, runtime.ErrTimeout) || !strings.Contains(err.Error(), "node-2 is still Evacuated. Once") || len(l.rebootsAsked()) > 0 {
		t.Fatalf("a reboot of node-2 that lost node-3 once node-2 was Evacuated = %v after %q, want it run out before the reboot with the ways on", err, l.rebootsAsked())
	}

	const ways = "node-2 is still Evacuated. Once the other members are back, %s. When one of them is lost for good, run %sincus cluster restore <remote>:node-2, then virga cluster remove <lost member>"

	want := fmt.Sprintf(ways, "go on with virga operation resume", "virga operation abandon, then ")

	_, err = l.reboot(t, r.ID)
	if !errors.Is(err, runtime.ErrRefused) || !strings.Contains(err.Error(), want) {
		t.Fatalf("its resume = %v, want it refused with %q", err, want)
	}

	remove := cluster.Remove.With(cluster.RemoveArgs{Member: "node-3"})

	_, err = l.operate(t, "cluster.remove", remove, "")
	if !errors.Is(err, runtime.ErrRefused) || !strings.Contains(err.Error(), "abandon "+r.ID) {
		t.Fatalf("the removal of node-3 before the abandon = %v, want it refused for the operation", err)
	}

	err = r.Records().Abandon(r.ID)
	if err != nil {
		t.Fatalf("Abandon: %v", err)
	}

	want = fmt.Sprintf(ways, "start this again", "")

	_, err = l.reboot(t, "")
	if !errors.Is(err, runtime.ErrRefused) || !strings.Contains(err.Error(), want) {
		t.Fatalf("another reboot of node-2 = %v, want it refused with %q", err, want)
	}

	_, err = l.operate(t, "cluster.remove", remove, "")
	if !errors.Is(err, runtime.ErrRefused) || !strings.Contains(err.Error(), "a majority needs 2") {
		t.Fatalf("the removal of node-3 before the restore = %v, want it refused for the majority", err)
	}

	a := plan.Action{Target: l.target(), Say: func(string) {}}

	srv, err := a.Target.Incus(t.Context(), l.nodes[0].URL())
	if err != nil {
		t.Fatalf("Incus: %v", err)
	}

	restore, err := srv.UpdateClusterMemberState("node-2", api.ClusterMemberStatePost{Action: "restore"})
	if err != nil || restore.Wait() != nil {
		t.Fatalf("the restore of node-2: %v", err)
	}

	_, err = l.operate(t, "cluster.remove", remove, "")
	if err != nil || len(l.status) != 2 {
		t.Fatalf("the removal of node-3 after the restore = %v with the members %v, want node-3 gone", err, l.status)
	}
}

func TestAResumedRebootAfterARefusedEvacuation(t *testing.T) {
	l := newLab(t, false)
	l.nodes[0].HandleFunc("/1.0/cluster/members/node-2/state", func(*http.Request) (int, any) {
		return http.StatusBadRequest, "no member can take the instances"
	})

	r, err := l.reboot(t, "")
	if err == nil || !strings.Contains(err.Error(), "no member can take the instances") {
		t.Fatalf("a reboot whose evacuation is refused = %v, want it failed with Incus's answer", err)
	}

	l.printed = func(line string) {
		if strings.HasPrefix(line, "gate the instances on node-2 were read") {
			l.lose(2)
		}
	}

	// Enough for a whole observation.
	incusos.ShortenReboot(t, 3*time.Second)

	_, err = l.reboot(t, r.ID)

	// The operation's own ways out follow the report at once.
	want := "node-3 is Offline: as the lab has it. Operation " + r.ID + " is unfinished."
	if !errors.Is(err, runtime.ErrTimeout) || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "Evacuated") {
		t.Fatalf("its resume with node-3 off = %v, want its first wait run out with %q and no word on an evacuation", err, want)
	}
}

func TestAResumedRebootWaitsForTheList(t *testing.T) {
	incusos.ShortenReboot(t, time.Second)

	l := newLab(t, false)
	l.nodes[1].HandleFunc("/os/1.0/system/:reboot", func(*http.Request) (int, any) {
		l.mu.Lock()
		defer l.mu.Unlock()

		l.listed = func() bool { return false }

		return http.StatusOK, nil // and node-2 hasn't gone down when the run is over
	})

	r, err := l.reboot(t, "")
	if err == nil || !strings.Contains(err.Error(), "step reboot node-2: ") {
		t.Fatalf("a reboot that never comes = %v, want its step failed", err)
	}

	_, err = l.reboot(t, r.ID)
	if !errors.Is(err, runtime.ErrTimeout) || !strings.Contains(err.Error(), "the cluster gives no list of its members. node-2 may still be Evacuated. Once") || len(l.rebootsAsked()) != 1 {
		t.Fatalf("its resume before node-2 has rebooted = %v after %q, want its first wait run out with the ways on and no other reboot", err, l.rebootsAsked())
	}

	l.booted["node-2"] = time.Now()
	asked := 0

	// The list is back once the gates have passed on an observation that asked each member for it.
	l.listed = func() bool {
		asked++

		return asked > len(l.nodes)
	}

	_, err = l.reboot(t, r.ID)
	if err != nil || len(l.rebootsAsked()) != 1 {
		t.Fatalf("its resume with the list back after its gates = %v after %q, want it done with no other reboot", err, l.rebootsAsked())
	}
}
