//go:build system

package system

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/env"
)

const (
	lockProfile = "virga-lock"
	holderKey   = "user.virga.holder"
)

func TestEnvLock(t *testing.T) {
	h := host(t)
	n := name(t)

	here, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}

	e, err := env.Create(h, env.Spec{Topology: oneNodeTopology(n), Release: "test", Settings: settings(t), Command: "test"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	held := lockHolder(t, n)
	if held.Host != here || held.PID != os.Getpid() || held.Command != "test" || held.Started.IsZero() {
		t.Fatalf("the lock after Create names %+v, want test on %s, pid %d", held, here, os.Getpid())
	}

	opened, err := env.Open(h, n)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	o := opened.Holder
	if o == nil || o.Host != held.Host || o.PID != held.PID || o.Command != held.Command || !o.Started.Equal(held.Started) {
		t.Fatalf("Open's Holder is %+v, want %+v", opened.Holder, held)
	}

	takenFrom, err := opened.Lock("again")
	if err != nil || takenFrom != nil {
		t.Fatalf("Lock of a lock this process holds = %+v, %v", takenFrom, err)
	}

	setHolder(t, n, `{"host":"elsewhere","pid":1}`)

	_, err = e.Lock("test")
	if !errors.Is(err, env.ErrLocked) || !strings.Contains(err.Error(), "elsewhere") || !strings.Contains(err.Error(), "virga env unlock") {
		t.Fatalf("Lock of a lock held on another host = %v", err)
	}

	dead := deadPID(t)
	setHolder(t, n, fmt.Sprintf(`{"host":%q,"pid":%d,"command":"gone"}`, here, dead))

	takenFrom, err = e.Lock("test")
	if err != nil || takenFrom == nil || takenFrom.PID != dead {
		t.Fatalf("Lock of the lock of dead pid %d = %+v, %v", dead, takenFrom, err)
	}

	held = lockHolder(t, n)
	if held.Host != here || held.PID != os.Getpid() {
		t.Fatalf("the lock after a takeover names %+v", held)
	}

	setHolder(t, n, "garbage")

	_, err = e.Lock("test")
	if !errors.Is(err, env.ErrLocked) || !strings.Contains(err.Error(), "virga env unlock") {
		t.Fatalf("Lock of a lock that holds garbage = %v", err)
	}

	_, err = env.Delete(h, n)
	if !errors.Is(err, env.ErrLocked) {
		t.Fatalf("Delete of an environment someone else holds = %v", err)
	}

	_, _, err = raw(t).GetProject(env.ProjectName(n))
	if err != nil {
		t.Fatalf("the project is gone after a refused Delete: %v", err)
	}

	removed, err := env.ForceUnlock(h, n)
	if err != nil || removed == nil {
		t.Fatalf("ForceUnlock = %+v, %v", removed, err)
	}

	requireUnlocked(t, n)

	err = e.Unlock()
	if err != nil {
		t.Fatalf("Unlock of an unlocked environment: %v", err)
	}

	requireUnlocked(t, n)

	removed, err = env.ForceUnlock(h, n)
	if err != nil || removed != nil {
		t.Fatalf("ForceUnlock of an unlocked environment = %+v, %v", removed, err)
	}

	_, err = e.Lock("test")
	if err != nil {
		t.Fatalf("Lock of an unlocked environment: %v", err)
	}

	_, err = env.Delete(h, n)
	if err != nil {
		t.Fatalf("Delete while this process holds the lock: %v", err)
	}

	requireGone(t, n, e.Settings.Pool)
}

func TestEnvLockRace(t *testing.T) {
	h := host(t)
	n := name(t)

	e, err := env.Create(h, env.Spec{Topology: oneNodeTopology(n), Release: "test", Settings: settings(t)})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	for round := range 20 {
		var wg sync.WaitGroup

		created := make([]bool, 8)
		errs := make([]error, 8)

		for i := range created {
			wg.Go(func() {
				created[i], errs[i] = e.Project.CreateProfile(lockProfile, map[string]string{holderKey: strconv.Itoa(i)})
			})
		}

		wg.Wait()

		err := errors.Join(errs...)
		if err != nil {
			t.Fatalf("round %d: CreateProfile: %v", round, err)
		}

		count := 0

		for _, c := range created {
			if c {
				count++
			}
		}

		if count != 1 {
			t.Fatalf("round %d: %d of 8 created the profile, want 1", round, count)
		}

		err = e.Project.DeleteProfile(lockProfile)
		if err != nil {
			t.Fatalf("round %d: DeleteProfile: %v", round, err)
		}
	}
}

func TestEnvSchema(t *testing.T) {
	h := host(t)
	n := name(t)

	e, err := env.Create(h, env.Spec{Topology: oneNodeTopology(n), Release: "test", Settings: settings(t)})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	r := raw(t)

	project, etag, err := r.GetProject(env.ProjectName(n))
	if err != nil {
		t.Fatalf("raw GetProject: %v", err)
	}

	put := project.Writable()
	put.Config["user.virga.schema"] = "99"

	err = r.UpdateProject(env.ProjectName(n), put, etag)
	if err != nil {
		t.Fatalf("raw UpdateProject: %v", err)
	}

	_, err = env.Open(h, n)
	if !errors.Is(err, env.ErrSchema) || !strings.Contains(err.Error(), "virga env delete") {
		t.Fatalf("Open of schema 99 = %v", err)
	}

	list, err := env.List(h)
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	i := slices.IndexFunc(list, func(s env.Summary) bool { return s.Name == n })
	if i < 0 {
		t.Fatalf("List lacks %s: %+v", n, list)
	}

	s := list[i]
	if s.Schema != "99" || s.Release != "test" || s.Nodes != 1 || s.Subnet == "" || s.Holder != nil {
		t.Fatalf("List has %+v", s)
	}

	here, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}

	dead := deadPID(t)

	err = r.UseProject(env.ProjectName(n)).CreateProfile(api.ProfilesPost{
		Name:       lockProfile,
		ProfilePut: api.ProfilePut{Config: map[string]string{holderKey: fmt.Sprintf(`{"host":%q,"pid":%d,"command":"gone"}`, here, dead)}},
	})
	if err != nil {
		t.Fatalf("raw CreateProfile %s: %v", lockProfile, err)
	}

	takenFrom, err := env.Delete(h, n)
	if err != nil || takenFrom == nil || takenFrom.PID != dead {
		t.Fatalf("Delete over the lock of dead pid %d = %+v, %v", dead, takenFrom, err)
	}

	requireGone(t, n, e.Settings.Pool)
}

// lockHolder reads the lock's holder behind env's back.
func lockHolder(t *testing.T, name string) env.Holder {
	t.Helper()

	profile, _, err := raw(t).UseProject(env.ProjectName(name)).GetProfile(lockProfile)
	if err != nil {
		t.Fatalf("raw GetProfile %s: %v", lockProfile, err)
	}

	var holder env.Holder

	err = json.Unmarshal([]byte(profile.Config[holderKey]), &holder)
	if err != nil {
		t.Fatalf("%s is %q: %v", holderKey, profile.Config[holderKey], err)
	}

	return holder
}

// setHolder writes the lock's holder behind env's back.
func setHolder(t *testing.T, name, value string) {
	t.Helper()

	r := raw(t).UseProject(env.ProjectName(name))

	profile, etag, err := r.GetProfile(lockProfile)
	if err != nil {
		t.Fatalf("raw GetProfile %s: %v", lockProfile, err)
	}

	put := profile.Writable()
	put.Config[holderKey] = value

	err = r.UpdateProfile(lockProfile, put, etag)
	if err != nil {
		t.Fatalf("raw UpdateProfile %s: %v", lockProfile, err)
	}
}

func requireUnlocked(t *testing.T, name string) {
	t.Helper()

	_, _, err := raw(t).UseProject(env.ProjectName(name)).GetProfile(lockProfile)
	if !api.StatusErrorCheck(err, http.StatusNotFound) {
		t.Fatalf("the profile %s is still there: %v", lockProfile, err)
	}
}

// deadPID is the PID of a process of this host that has exited.
func deadPID(t *testing.T) int {
	t.Helper()

	cmd := exec.Command("true")

	err := cmd.Run()
	if err != nil {
		t.Fatalf("running true: %v", err)
	}

	return cmd.Process.Pid
}
