package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/seam"
	"hosaka.cc/virga/tofu"
)

// scenarioEnv is the directory of the scenario that a test interrupts, set in the process the test starts for it.
const scenarioEnv = "VIRGA_TEST_SCENARIO"

// interrupted starts this test again as a scenario in dir, in a process of its own, and sends its group SIGTERM once ready holds, as often as signals says. It fails the test unless the signal ends the process within limit.
func interrupted(t *testing.T, dir string, ready func() bool, signals int, limit time.Duration) {
	t.Helper()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var out bytes.Buffer

	scenario := exec.CommandContext(ctx, exe, "-test.run=^"+t.Name()+"$", "-test.v")
	scenario.Env = append(os.Environ(), scenarioEnv+"="+dir, "TMPDIR="+dir)
	scenario.Stdout, scenario.Stderr = &out, &out
	scenario.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	err = scenario.Start()
	if err != nil {
		t.Fatal(err)
	}

	ended := make(chan struct{})

	go func() {
		defer close(ended)

		err = scenario.Wait()
	}()

	for deadline := time.Now().Add(time.Minute); !ready(); {
		select {
		case <-ended:
			t.Fatalf("the scenario ended with %v before it was interrupted:\n%s", err, &out)
		case <-time.After(10 * time.Millisecond):
		}

		if time.Now().After(deadline) {
			cancel()
			<-ended
			t.Fatalf("the scenario has nothing to interrupt after a minute:\n%s", &out)
		}
	}

	for i := range signals {
		if i > 0 {
			time.Sleep(200 * time.Millisecond)
		}

		_ = syscall.Kill(-scenario.Process.Pid, syscall.SIGTERM)
	}

	select {
	case <-ended:
	case <-time.After(limit):
		cancel()
		<-ended
		t.Fatalf("the scenario goes on %s after it was interrupted:\n%s", limit, &out)
	}

	exit, isExit := errors.AsType[*exec.ExitError](err)
	if !isExit || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGTERM {
		t.Errorf("the scenario ended with %v, want %s to end it:\n%s", err, syscall.SIGTERM, &out)
	}
}

// endGroup ends what is left of the process group whose leader's id is in file, when the test ends.
func endGroup(t *testing.T, file string) {
	t.Helper()

	t.Cleanup(func() {
		written, _ := os.ReadFile(file)

		pid, err := strconv.Atoi(strings.TrimSpace(string(written)))
		if err == nil {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
	})
}

// write writes the file name of dir, which can be run.
func write(t *testing.T, dir, name, content string) {
	t.Helper()

	err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o700)
	if err != nil {
		t.Fatal(err)
	}
}

func TestInterruptOfAScenarioEndsItsCommand(t *testing.T) {
	dir := os.Getenv(scenarioEnv)
	if dir != "" {
		m := newBooter(filepath.Join(dir, "boot.sh"))
		c, _ := losing(t, true, nil)
		c.modules = []module.Module{m}

		c.Do(t, m.boot.With(struct{}{}))

		return
	}

	dir = t.TempDir()
	conf := filepath.Join(dir, "conf")

	write(t, dir, "boot.sh", `#!/bin/sh
cd "$(dirname "$0")"
echo $$ >pid
trap 'kill -9 $!; touch ended; exit 1' TERM
sleep 60 &
printf %s "$INCUS_CONF" >conf.new
mv conf.new conf
wait
`)
	endGroup(t, filepath.Join(dir, "pid"))

	// Half of what a command that ignores the signal gets.
	interrupted(t, dir, func() bool { return exists(conf) }, 1, 5*time.Second)

	if !exists(filepath.Join(dir, "ended")) {
		t.Error("the command didn't end by its own trap")
	}

	written, err := os.ReadFile(conf)
	if err != nil || !strings.HasPrefix(string(written), dir) || exists(string(written)) {
		t.Errorf("the command's INCUS_CONF is %q, %v, want a directory in %s that is gone", written, err, dir)
	}
}

// exists reports whether something is at path.
func exists(path string) bool {
	_, err := os.Stat(path)

	return !errors.Is(err, fs.ErrNotExist)
}

func TestInterruptOfAScenarioKeepsTofusState(t *testing.T) {
	interruptedApply(t, 1, "")
}

func TestASecondInterruptLeavesTofuItsTime(t *testing.T) {
	interruptedApply(t, 2, "FAKE_TOFU_LINGER=1\n")
}

// interruptedApply interrupts a scenario while the fake tofu, which has settings, applies, as often as signals says. It fails the test unless tofu is interrupted once and its state is kept.
func interruptedApply(t *testing.T, signals int, settings string) {
	t.Helper()

	const cluster = "env:lab:1"

	dir := os.Getenv(scenarioEnv)
	if dir != "" {
		c := applying(t, dir, cluster)
		c.Do(t, tofu.Apply.With(tofu.ApplyArgs{}))

		return
	}

	command, err := filepath.Abs("../tofu/testdata/tofu")
	if err != nil {
		t.Fatal(err)
	}

	dir = t.TempDir()
	log := filepath.Join(dir, "tofu.log")

	err = os.Symlink(command, filepath.Join(dir, "tofu"))
	if err != nil {
		t.Fatal(err)
	}

	// The fake runs its settings as a part of itself.
	write(t, dir, "settings", "FAKE_TOFU_HANG=1\nFAKE_TOFU_LOG='"+log+"'\necho $$ >'"+dir+"/pid'\n"+settings)
	endGroup(t, filepath.Join(dir, "pid"))

	interrupted(t, dir, func() bool {
		logs, _ := filepath.Glob(filepath.Join(engine.RunDir(dir, "*"), "log"))

		return len(logs) == 1 && strings.Contains(read(t, logs[0]), "tofu hangs")
	}, signals, 20*time.Second)

	got := strings.Count(read(t, log), "signal: INT")
	if got != 1 {
		t.Errorf("tofu was interrupted %d times, want once", got)
	}

	docs, err := engine.FileKeeper(dir).Load(t.Context(), cluster)
	if err != nil {
		t.Fatal(err)
	}

	var kept tofu.Kept

	err = json.Unmarshal(docs["tofu"], &kept)
	if err != nil || kept.State == "" || kept.InFlight != "" {
		t.Errorf("the module keeps %s, %v, want tofu's state and none in flight", docs["tofu"], err)
	}
}

// read is what the file at path holds.
func read(t *testing.T, path string) string {
	t.Helper()

	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return string(content)
}

// applying is losing's cluster under the identity id, with a root that the tofu in dir applies. Its run and what the modules keep are in dir too.
func applying(t *testing.T, dir, id string) *Cluster {
	t.Helper()
	t.Setenv("PATH", dir+string(filepath.ListSeparator)+os.Getenv("PATH"))
	t.Setenv("XDG_CACHE_HOME", dir)

	repository(t, map[string]string{"virga/go.mod": "module example.test/virga\n", "infra/main.tf": ""})

	c, _ := losing(t, true, nil)
	c.modules = []module.Module{incusos.Module{}, tofu.Module{}}

	target := c.run.Target()
	target.ID, target.Keeper = id, engine.FileKeeper(dir)

	r, err := engine.Start(engine.Options{
		StateDir: dir, Out: c.out, Target: target, Modules: c.modules,
		Seam: &seam.Manifest{Root: "infra", Providers: []string{"lxc/incus"}}, Facts: &seam.Facts{},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	t.Cleanup(func() { _ = r.Close() })

	c.run = r

	return c
}
