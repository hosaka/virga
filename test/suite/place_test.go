package suite

import (
	"runtime/debug"
	"slices"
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

// noneFree is what a claim says that gives up on places in use.
func noneFree(inUse string) string {
	return "no environment came free, " + inUse + ". VIRGA_SYSTEM_ENVS sets how many the tests use at once"
}

func requireGivesUp(t *testing.T, c claim, want string) {
	t.Helper()

	p, err := soon(c).take()
	if err == nil {
		t.Fatalf("take gave place %d, want the error %q", p.number, want)
	}

	if err.Error() != want {
		t.Fatalf("take = %q, want %q", err, want)
	}
}

// requireWaits takes a place for c, which has to say want once, and runs meanwhile when it does.
func requireWaits(t *testing.T, c claim, want string, meanwhile func()) *place {
	t.Helper()

	var said []string

	c.waiting = func(line string) {
		said = append(said, line)

		meanwhile()
	}

	p, err := c.take()
	if err != nil {
		t.Fatalf("take = %v, having said %q", err, said)
	}

	t.Cleanup(func() { requireRelease(t, p) })

	if !slices.Equal(said, []string{want}) {
		t.Fatalf("waiting was told %q, want %q", said, want)
	}

	return p
}

func requireIdle(t *testing.T, c claim, number int) *place {
	t.Helper()

	p, err := c.idle(number)
	if err != nil || p == nil || p.number != number {
		t.Fatalf("idle(%d) of a free place = %v, %v, want the place", number, p, err)
	}

	t.Cleanup(func() { requireRelease(t, p) })

	return p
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
	requireGivesUp(t, claimIn(t, dir, 1, "host (pid 2)"), noneFree(oneInUse))
}

func TestTakePlaceNamesAHolderThatHasNotWrittenYet(t *testing.T) {
	dir := t.TempDir()
	c := claimIn(t, dir, 1, "host (pid 2)")

	f, err := lock(c.placeFile(1), syscall.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = f.Close() })

	requireGivesUp(t, c, noneFree("1 of 1 in use: an unnamed run"))
}

func TestTakePlaceOfTwoSettings(t *testing.T) {
	dir := t.TempDir()
	two := claimIn(t, dir, 2, "cluster/remove (pid 1)")

	requireTake(t, two, 1)
	requireRelease(t, requireTake(t, two, 2))
	requireGivesUp(t, claimIn(t, dir, 1, "host (pid 2)"), noneFree(oneInUse))
	requireTake(t, two, 2)
}

func TestTakePlaceAlone(t *testing.T) {
	// Without a GC no finalizer unlocks a file that a failed try kept.
	defer debug.SetGCPercent(debug.SetGCPercent(-1))

	dir := t.TempDir()
	two := claimIn(t, dir, 2, "host (pid 4)")
	first := requireTake(t, claimIn(t, dir, 2, "host (pid 1)"), 1)
	second := requireTake(t, claimIn(t, dir, 2, "cluster/remove (pid 2)"), 2)

	alone := claimIn(t, dir, 1, "ci (pid 3)")
	alone.alone = true

	requireGivesUp(t, two, noneFree("2 of 2 in use: host (pid 1), cluster/remove (pid 2)"))
	requireRelease(t, first)
	requireGivesUp(t, alone, "the host didn't come free, other system tests use it")

	whole := requireWaits(t, alone, "waiting for the whole host, other system tests use it", func() { requireRelease(t, second) })
	if whole.number != 1 {
		t.Fatalf("alone got place %d, want 1", whole.number)
	}

	requireGivesUp(t, two, "no environment came free, the whole host in use: ci (pid 3)")

	p := requireWaits(t, two, "waiting for an environment, the whole host in use: ci (pid 3)", func() { requireRelease(t, whole) })
	if p.number != 1 {
		t.Fatalf("take after alone = place %d, want 1", p.number)
	}
}

func TestAWaitingClaimKeepsNoFreePlaceFromIdle(t *testing.T) {
	dir := t.TempDir()
	held := requireTake(t, claimIn(t, dir, 1, "host (pid 1)"), 1)
	stopper := claimIn(t, dir, 2, "env (pid 2)")

	requireWaits(t, claimIn(t, dir, 1, "host (pid 3)"), "waiting for an environment, 1 of 1 in use: host (pid 1)", func() {
		requireRelease(t, requireIdle(t, stopper, 2))
		requireRelease(t, held)
	})

	dir = t.TempDir()
	stopper.dir = dir
	other := requireTake(t, claimIn(t, dir, 1, "host (pid 4)"), 1)
	alone := claimIn(t, dir, 2, "ci (pid 5)")
	alone.alone = true

	requireWaits(t, alone, "waiting for the whole host, other system tests use it", func() {
		requireRelease(t, requireIdle(t, stopper, 2))
		requireRelease(t, other)
	})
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

	requireGivesUp(t, c, noneFree("2 of 2 in use: host (pid 1), env (pid 2)"))
	requireRelease(t, p)
	requireTake(t, c, 2)
}

func TestTextsNameWhatTheTryFoundHeld(t *testing.T) {
	dir := t.TempDir()
	holder := requireTake(t, claimIn(t, dir, 1, "cluster/remove (pid 1)"), 1)
	c := claimIn(t, dir, 1, "host (pid 2)")

	p, held, err := c.try()
	if err != nil || p != nil {
		t.Fatalf("try = %v, %v, want no place", p, err)
	}

	requireRelease(t, holder)

	waiting, _, err := c.texts(held)
	if err != nil || waiting != "waiting for an environment, "+oneInUse {
		t.Errorf("texts after the holder left = %q, %v, want the holder the try found", waiting, err)
	}
}
