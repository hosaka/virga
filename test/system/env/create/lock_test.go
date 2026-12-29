//go:build system

package create

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/test/suite"
)

func TestEnvLock(t *testing.T) {
	h := suite.Host(t)
	n := suite.Name(t)

	here, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}

	e, err := env.Create(h, env.Spec{Topology: suite.OneNodeTopology(n), Release: "test", Settings: suite.Settings(t), Command: "test"})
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

	suite.SetHolder(t, n, `{"host":"elsewhere","pid":1}`)

	_, err = e.Lock("test")
	if !errors.Is(err, env.ErrLocked) || !strings.Contains(err.Error(), "elsewhere") || !strings.Contains(err.Error(), "virga env unlock") {
		t.Fatalf("Lock of a lock held on another host = %v", err)
	}

	dead := deadPID(t)
	suite.SetHolder(t, n, fmt.Sprintf(`{"host":%q,"pid":%d,"command":"gone"}`, here, dead))

	takenFrom, err = e.Lock("test")
	if err != nil || takenFrom == nil || takenFrom.PID != dead {
		t.Fatalf("Lock of the lock of dead pid %d = %+v, %v", dead, takenFrom, err)
	}

	held = lockHolder(t, n)
	if held.Host != here || held.PID != os.Getpid() {
		t.Fatalf("the lock after a takeover names %+v", held)
	}

	suite.SetHolder(t, n, "garbage")

	_, err = e.Lock("test")
	if !errors.Is(err, env.ErrLocked) || !strings.Contains(err.Error(), "virga env unlock") {
		t.Fatalf("Lock of a lock that holds garbage = %v", err)
	}

	_, err = env.Delete(h, n)
	if !errors.Is(err, env.ErrLocked) {
		t.Fatalf("Delete of an environment someone else holds = %v", err)
	}

	_, _, err = suite.Raw(t).GetProject(env.ProjectName(n))
	if err != nil {
		t.Fatalf("the project is gone after a refused Delete: %v", err)
	}

	removed, err := env.ForceUnlock(h, n)
	if err != nil || removed == nil {
		t.Fatalf("ForceUnlock = %+v, %v", removed, err)
	}

	suite.RequireUnlocked(t, n)

	err = e.Unlock()
	if err != nil {
		t.Fatalf("Unlock of an unlocked environment: %v", err)
	}

	suite.RequireUnlocked(t, n)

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

	suite.RequireGone(t, n, e.Settings.Pool)
}

func TestEnvLockRace(t *testing.T) {
	h := suite.Host(t)
	n := suite.Name(t)

	e, err := env.Create(h, env.Spec{Topology: suite.OneNodeTopology(n), Release: "test", Settings: suite.Settings(t)})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	for round := range 20 {
		var wg sync.WaitGroup

		created := make([]bool, 8)
		errs := make([]error, 8)

		for i := range created {
			wg.Go(func() {
				created[i], errs[i] = e.Project.CreateProfile(suite.LockProfile, map[string]string{suite.HolderKey: strconv.Itoa(i)})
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

		err = e.Project.DeleteProfile(suite.LockProfile)
		if err != nil {
			t.Fatalf("round %d: DeleteProfile: %v", round, err)
		}
	}
}

func TestEnvSchema(t *testing.T) {
	h := suite.Host(t)
	n := suite.Name(t)

	e, err := env.Create(h, env.Spec{Topology: suite.OneNodeTopology(n), Release: "test", Settings: suite.Settings(t)})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	r := suite.Raw(t)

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
		Name:       suite.LockProfile,
		ProfilePut: api.ProfilePut{Config: map[string]string{suite.HolderKey: fmt.Sprintf(`{"host":%q,"pid":%d,"command":"gone"}`, here, dead)}},
	})
	if err != nil {
		t.Fatalf("raw CreateProfile %s: %v", suite.LockProfile, err)
	}

	takenFrom, err := env.Delete(h, n)
	if err != nil || takenFrom == nil || takenFrom.PID != dead {
		t.Fatalf("Delete over the lock of dead pid %d = %+v, %v", dead, takenFrom, err)
	}

	suite.RequireGone(t, n, e.Settings.Pool)
}

// lockHolder reads the lock's holder behind env's back.
func lockHolder(t *testing.T, name string) env.Holder {
	t.Helper()

	profile, _, err := suite.Raw(t).UseProject(env.ProjectName(name)).GetProfile(suite.LockProfile)
	if err != nil {
		t.Fatalf("raw GetProfile %s: %v", suite.LockProfile, err)
	}

	var holder env.Holder

	err = json.Unmarshal([]byte(profile.Config[suite.HolderKey]), &holder)
	if err != nil {
		t.Fatalf("%s is %q: %v", suite.HolderKey, profile.Config[suite.HolderKey], err)
	}

	return holder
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
