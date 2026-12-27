package incusos_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	"github.com/lxc/incus-os/incus-osd/api/images"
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

// lab is a cluster of three fakes that do what an update, an evacuation, a restore, a reboot and a removal ask of them. A field is set before a run, or by listed, evacuated and printed, which are called one at a time.
type lab struct {
	nodes     []*fake.Node
	hooks     []module.Module // that a run has beside incusos and cluster
	target    func() *module.Target
	state     string
	mu        sync.Mutex
	status    map[string]string // of each member
	booted    map[string]time.Time
	offers    string            // the release the provider has, which a check stages
	runs      map[string]string // the release of each member, as the next two
	staged    map[string]string
	picked    map[string]string // what it boots in place of the staged one, "" for that
	checked   map[string]time.Time
	starting  bool        // whether node-2 isn't ready yet once it has booted again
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
		offers:    release,
		runs:      map[string]string{},
		staged:    map[string]string{},
		picked:    map[string]string{},
		checked:   map[string]time.Time{},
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
		l.status[l.name(i)], l.booted[l.name(i)], l.runs[l.name(i)] = "Online", time.Now().Add(-time.Hour), release
	}

	index := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		l.mu.Lock()
		defer l.mu.Unlock()

		_, _ = w.Write(fake.SignedIndex(t, images.Index{Format: "1.0", Updates: []images.UpdateFull{releaseOn(l.offers, "stable")}}))
	}))
	t.Cleanup(index.Close)

	for i := range l.nodes {
		l.serve(t, i, index.URL+"/os")
	}

	return l
}

func (l *lab) name(i int) string {
	return fmt.Sprintf("node-%d", i+1)
}

// serve makes node i answer as a member whose images provider is at url.
func (l *lab) serve(t *testing.T, i int, url string) {
	t.Helper()

	n := l.nodes[i]

	n.Handle("/1.0", l.root(l.name(i)))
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

	for m := range l.nodes {
		l.serveState(n, l.name(m))
	}

	served := installedAPI(t, l.target())
	served["/os/1.0/system/provider"], served["/os/1.0/debug/log"] = provider("images", url), nil

	for path, metadata := range served {
		n.HandleFunc(path, func(r *http.Request) (int, any) { return l.incusOS(i, r, metadata) })
	}

	n.HandleFunc("/os/1.0/system/:reboot", func(*http.Request) (int, any) {
		l.mu.Lock()
		defer l.mu.Unlock()

		name := l.name(i)
		l.booted[name], l.runs[name] = time.Now(), cmp.Or(l.picked[name], l.staged[name], l.runs[name])

		return http.StatusOK, nil
	})

	n.HandleFunc("/os/1.0/system/update/:check", func(*http.Request) (int, any) {
		l.mu.Lock()
		defer l.mu.Unlock()

		l.checked[l.name(i)], l.staged[l.name(i)] = time.Now(), l.offers

		return http.StatusOK, nil
	})
}

// root is what member's Incus answers at /1.0.
func (*lab) root(member string) api.Server {
	root := incusRoot(member)
	root.APIExtensions = append(root.APIExtensions, "instance_all_projects", "storage", "storage_volumes_all_projects")
	root.Environment.CertificateFingerprint = "f1"

	return root
}

// serveState makes n take the evacuation and the restore of member, each done once it is waited for.
func (l *lab) serveState(n *fake.Node, member string) {
	n.HandleFunc("/1.0/cluster/members/"+member+"/state", func(r *http.Request) (int, any) {
		var post api.ClusterMemberStatePost

		err := json.NewDecoder(r.Body).Decode(&post)
		if err != nil {
			return http.StatusBadRequest, err.Error()
		}

		return http.StatusAccepted, api.Operation{ID: post.Action + "-" + member, Class: api.OperationClassTask, Status: api.Running.String(), StatusCode: api.Running}
	})

	for action, status := range map[string]string{"evacuate": "Evacuated", "restore": "Online"} {
		id := action + "-" + member

		n.HandleFunc("/1.0/operations/"+id+"/wait", func(*http.Request) (int, any) {
			l.mu.Lock()
			defer l.mu.Unlock()

			l.status[member] = status
			if action == "evacuate" {
				l.evacuated()
			}

			return http.StatusOK, api.Operation{ID: id, Class: api.OperationClassTask, Status: api.Success.String(), StatusCode: api.Success}
		})
	}
}

// member is node i as the list has it.
func (l *lab) member(i int) api.ClusterMember {
	m := api.ClusterMember{ServerName: l.name(i), URL: l.nodes[i].URL(), Status: l.status[l.name(i)], Message: "as the lab has it"}
	m.Roles = []string{"database"}

	return m
}

// incusOS is what node i answers r with, or the member it passes r on to: metadata, and what the lab has of that one's boot, releases and checks.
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

	switch r.URL.Path {
	case "/os/1.0":
		return http.StatusOK, map[string]any{"environment": map[string]any{
			"os_version": l.runs[name], "os_version_next": l.staged[name], "system_is_ready": name != "node-2" || !l.starting, "uptime": int(time.Since(l.booted[name]).Seconds()),
		}}
	case "/os/1.0/debug/log":
		return http.StatusOK, []map[string]string{{"_BOOT_ID": l.booted[name].String()}}
	case "/os/1.0/system/update":
		return http.StatusOK, osapi.SystemUpdate{
			Config: osapi.SystemUpdateConfig{Channel: "stable", CheckFrequency: "never"},
			State:  osapi.SystemUpdateState{LastCheck: l.checked[name], Status: "OS update check completed"},
		}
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

// update updates the cluster, or goes on with the operation resume.
func (l *lab) update(t *testing.T, resume string) (*runtime.Run, error) {
	t.Helper()

	return l.operate(t, "incusos.update", incusos.Update.With(incusos.UpdateArgs{}), resume)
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

		return http.StatusOK, l.root("node-1")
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

func TestARebootStoppedBeforeTheRestoreGoesOn(t *testing.T) {
	const see = "See to what the report names and resume the operation, which restores node-2. "

	// node-1 passes no request to node-2 while apart says so.
	parted := func(l *lab, apart *atomic.Bool) {
		apart.Store(true)
		l.nodes[0].HandleFunc("/1.0", func(r *http.Request) (int, any) {
			if r.URL.Query().Get("target") == "node-2" && apart.Load() {
				return http.StatusServiceUnavailable, "node-2 isn't reached"
			}

			return http.StatusOK, l.root("node-1")
		})
	}

	for wait, tc := range map[string]struct {
		broken func(l *lab) (mend func())
		want   string
	}{
		"node-2 is ready and back in the cluster": {
			func(l *lab) func() {
				l.evacuated = func() { l.starting = true }

				return func() { l.starting = false }
			},
			see + "Once its Incus answers, incus cluster restore <remote>:node-2 brings back what can't wait",
		},
		"node-2 and the others reach each other": {
			func(l *lab) func() {
				var apart atomic.Bool

				parted(l, &apart)

				return func() { apart.Store(false) }
			},
			see + "Through a member that reaches it, incus cluster restore <remote>:node-2 brings back what can't wait",
		},
	} {
		t.Run(wait, func(t *testing.T) {
			incusos.ShortenReboot(t, 3*time.Second)

			l := newLab(t, false)
			mend := tc.broken(l)

			r, err := l.reboot(t, "")
			requireFails(t, err, "wait "+wait+": ")
			requireFails(t, err, ". "+tc.want+". Operation "+r.ID+" is unfinished.")

			if l.status["node-2"] != "Evacuated" {
				t.Errorf("node-2 is %s once the reboot stopped, want it Evacuated", l.status["node-2"])
			}

			mend()

			_, err = l.reboot(t, r.ID)
			if err != nil || len(l.rebootsAsked()) != 1 || l.status["node-2"] != "Online" {
				t.Fatalf("its resume = %v after %q, node-2 %s, want it done with no other reboot and node-2 Online", err, l.rebootsAsked(), l.status["node-2"])
			}
		})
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

// The releases that the lab's provider has after the one its members run.
const (
	newer  = "209901010000"
	newest = "209902010000"
)

func TestAnUpdateThatMissedItsTargetStartsOver(t *testing.T) {
	const startOver = "Run virga operation abandon and the update again, which brings every member to the newest release"

	for name, tc := range map[string]struct {
		line      string // of the first run, at which the cluster changes
		change    func(l *lab)
		want, end string // how the run stops, and the release of every member after the next update
	}{
		"a member booted a later release": {
			line:   "wait every member is online: done",
			change: func(l *lab) { l.offers, l.staged["node-1"] = newest, newest },
			want:   "wait node-1 runs " + newer + ": node-1 booted " + newest + ", not " + newer + ". IncusOS may have staged a newer release mid-roll, or the older image was picked at the boot menu. " + startOver,
			end:    newest,
		},
		"a member booted the older image": {
			line:   "wait node-1 staged " + newer + ": done",
			change: func(l *lab) { l.picked["node-1"] = release },
			want:   "wait node-1 runs " + newer + ": node-1 booted " + release + ", not " + newer + ". IncusOS may have staged a newer release mid-roll, or the older image was picked at the boot menu. " + startOver,
			end:    newer,
		},
		"a check staged a later release": {
			line:   "wait node-1 staged " + newer + ": done",
			change: func(l *lab) { l.offers = newest },
			want:   "wait node-2 staged " + newer + ": node-2 finished its check and staged " + newest + ", not " + newer + ". No member was rebooted. " + startOver,
			end:    newest,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			l := newLab(t, false)
			l.offers = newer
			l.printed = func(line string) {
				if line == tc.line {
					tc.change(l)
				}
			}

			r, err := l.update(t, "")
			requireFails(t, err, tc.want+". Operation "+r.ID+" is unfinished.")

			asked := len(l.rebootsAsked())
			l.printed, l.picked = func(string) {}, map[string]string{}

			_, err = l.update(t, r.ID)
			requireFails(t, err, startOver+". Operation "+r.ID+" is unfinished.")

			if len(l.rebootsAsked()) != asked {
				t.Errorf("the resume asked for %q, want no other reboot", l.rebootsAsked())
			}

			err = r.Records().Abandon(r.ID)
			if err != nil {
				t.Fatalf("Abandon: %v", err)
			}

			_, err = l.update(t, "")
			requireHolds(t, "the next update", err)

			for member, runs := range l.runs {
				if runs != tc.end || l.status[member] != "Online" {
					t.Errorf("after the next update %s runs %s and is %s, want %s and Online", member, runs, l.status[member], tc.end)
				}
			}
		})
	}
}
