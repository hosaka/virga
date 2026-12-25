package suite

import (
	"strings"
	"syscall"
	"testing"
	"time"
)

const oneInUse = "1 of 1 in use: cluster/remove (pid 1)"

// claimIn is a claim on the places in dir that waits far longer than any test.
func claimIn(t *testing.T, dir string, envs int, holder string) claim {
	t.Helper()

	poll := placePoll
	placePoll = 5 * time.Millisecond

	t.Cleanup(func() { placePoll = poll })

	return claim{dir: dir, envs: envs, holder: holder, giveUp: time.Now().Add(time.Minute)}
}

// soon is c giving up shortly.
func soon(c claim) claim {
	c.giveUp = time.Now().Add(50 * time.Millisecond)

	return c
}

func requireTake(t *testing.T, c claim, number int) *place {
	t.Helper()

	p, err := c.take()
	if err != nil {
		t.Fatal(err)
	}

	if p.number != number {
		t.Fatalf("take gave place %d, want %d", p.number, number)
	}

	// The cleanup also keeps p reachable, so no finalizer unlocks its files during the test.
	t.Cleanup(func() { requireRelease(t, p) })

	return p
}

func requireGivesUp(t *testing.T, c claim, inUse string) {
	t.Helper()

	want := "no environment came free, " + inUse + ". VIRGA_SYSTEM_ENVS sets how many the tests use at once"

	p, err := soon(c).take()
	if err == nil {
		t.Fatalf("take gave place %d, want the error %q", p.number, want)
	}

	if err.Error() != want {
		t.Fatalf("take = %q, want %q", err, want)
	}
}

func requireRelease(t *testing.T, p *place) {
	t.Helper()

	err := p.release()
	if err != nil {
		t.Fatal(err)
	}
}

func TestEnvs(t *testing.T) {
	for value, want := range map[string]int{"": 1, "1": 1, "3": 3} {
		t.Setenv("VIRGA_SYSTEM_ENVS", value)

		got, err := envs()
		if err != nil || got != want {
			t.Errorf("envs() with %q = %d, %v, want %d", value, got, err, want)
		}
	}

	for _, value := range []string{"0", "-1", "two", "2 "} {
		t.Setenv("VIRGA_SYSTEM_ENVS", value)

		got, err := envs()
		if err == nil || !strings.Contains(err.Error(), "VIRGA_SYSTEM_ENVS") || !strings.Contains(err.Error(), value) {
			t.Errorf("envs() with %q = %d, %v, want an error that names the variable and the value", value, got, err)
		}
	}
}

func TestTakePlaceGivesTheLowestFree(t *testing.T) {
	dir := t.TempDir()
	c := claimIn(t, dir, 2, "host (pid 1)")

	first := requireTake(t, c, 1)
	requireTake(t, c, 2)
	requireRelease(t, first)
	requireTake(t, c, 1)
}

func TestTakePlaceWaits(t *testing.T) {
	dir := t.TempDir()
	first := requireTake(t, claimIn(t, dir, 1, "cluster/remove (pid 1)"), 1)

	said := make(chan string, 100)
	c := claimIn(t, dir, 1, "host (pid 2)")
	c.waiting = func(line string) { said <- line }

	type result struct {
		p   *place
		err error
	}

	done := make(chan result)

	go func() {
		p, err := c.take()
		done <- result{p, err}
	}()

	want := "waiting for an environment, " + oneInUse

	select {
	case line := <-said:
		if line != want {
			t.Errorf("waiting was told %q, want %q", line, want)
		}

	case r := <-done:
		t.Fatalf("take returned %v, %v before it said it waits", r.p, r.err)
	}

	time.Sleep(10 * placePoll)
	requireRelease(t, first)

	r := <-done
	if r.err != nil || r.p.number != 1 {
		t.Fatalf("take after the release = %v, %v, want place 1", r.p, r.err)
	}

	if len(said) != 0 {
		t.Errorf("waiting was called %d more times, want once", len(said))
	}
}

func TestTakePlaceGivesUp(t *testing.T) {
	dir := t.TempDir()
	requireTake(t, claimIn(t, dir, 1, "cluster/remove (pid 1)"), 1)
	requireGivesUp(t, claimIn(t, dir, 1, "host (pid 2)"), oneInUse)
}

func TestTakePlaceNamesAHolderThatHasNotWrittenYet(t *testing.T) {
	dir := t.TempDir()
	c := claimIn(t, dir, 1, "host (pid 2)")

	f, err := lock(c.placeFile(1), syscall.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = f.Close() })

	requireGivesUp(t, c, "1 of 1 in use: an unnamed run")
}

func TestTakePlaceOfTwoSettings(t *testing.T) {
	dir := t.TempDir()
	two := claimIn(t, dir, 2, "cluster/remove (pid 1)")

	requireTake(t, two, 1)
	requireRelease(t, requireTake(t, two, 2))
	requireGivesUp(t, claimIn(t, dir, 1, "host (pid 2)"), oneInUse)
	requireTake(t, two, 2)
}

func TestTakePlaceAlone(t *testing.T) {
	dir := t.TempDir()
	first := requireTake(t, claimIn(t, dir, 2, "host (pid 1)"), 1)
	second := requireTake(t, claimIn(t, dir, 2, "cluster/remove (pid 2)"), 2)
	requireRelease(t, first)

	alone := claimIn(t, dir, 1, "ci (pid 3)")
	alone.alone = true

	requireGivesUp(t, alone, "1 of 2 in use: cluster/remove (pid 2)")
	requireRelease(t, second)

	whole := requireTake(t, alone, 1)
	two := claimIn(t, dir, 2, "host (pid 4)")

	requireGivesUp(t, two, "1 of 2 in use: ci (pid 3)")
	requireRelease(t, whole)
	requireTake(t, two, 1)
}

func TestIdlePlace(t *testing.T) {
	dir := t.TempDir()
	c := claimIn(t, dir, 2, "host (pid 1)")

	requireTake(t, c, 1)
	second := requireTake(t, c, 2)
	stopper := claimIn(t, dir, 2, "env (pid 2)")

	p, err := stopper.idle(2)
	if err != nil || p != nil {
		t.Fatalf("idle(2) of a held place = %v, %v, want none", p, err)
	}

	requireRelease(t, second)

	p, err = stopper.idle(2)
	if err != nil || p == nil || p.number != 2 {
		t.Fatalf("idle(2) of a free place = %v, %v, want place 2", p, err)
	}

	requireGivesUp(t, c, "2 of 2 in use: host (pid 1), env (pid 2)")
	requireRelease(t, p)
	requireTake(t, c, 2)
}
