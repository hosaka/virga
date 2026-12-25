package module

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/lxc/incus/v7/shared/api"
)

// AskPeers has every member the cluster lists pass GET /1.0 to every other at once, each within RequestTimeout, and is every failure, named by its nodes. The members of except are neither asked nor asked for. A member whose own address can't be dialed is passed over when another reached it.
func (t *Target) AskPeers(ctx context.Context, except ...string) error {
	c, reads := t.readCore(ctx)
	if c.Server == nil {
		return errors.Join(ErrNoCluster, noMember(reads))
	}

	members := slices.DeleteFunc(slices.Sorted(maps.Keys(c.Members)), func(name string) bool { return slices.Contains(except, name) })
	if len(members) < 2 {
		return nil
	}

	asked := make([][]peerRequest, len(members))

	var wg sync.WaitGroup

	for i, member := range members {
		others := slices.Delete(slices.Clone(members), i, i+1)

		wg.Go(func() {
			asked[i] = t.askOthers(ctx, member, c.Nodes[member].Address, others)
		})
	}

	wg.Wait()

	failed := failures(slices.Concat(asked...))
	if len(failed) == 0 {
		return nil
	}

	return failed
}

// noMember is what each candidate answered when none did as a member.
func noMember(reads []read) error {
	reasons := make([]error, len(reads))

	for i, r := range reads {
		if r.err != nil {
			reasons[i] = fmt.Errorf("%s: %w", r.candidate, r.err)
		} else {
			reasons[i] = fmt.Errorf("%s isn't clustered", r.candidate)
		}
	}

	return errors.Join(reasons...)
}

// askOthers has member, at address, pass GET /1.0 to each of others at once, all within RequestTimeout. It is the connection to member alone when that failed.
func (t *Target) askOthers(ctx context.Context, member, address string, others []string) []peerRequest {
	ctx, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()

	srv, err := t.Incus(ctx, "https://"+address)
	if err != nil {
		return []peerRequest{{member: member, err: err}}
	}

	requests := make([]peerRequest, len(others))

	var wg sync.WaitGroup

	for i, other := range others {
		wg.Go(func() {
			_, _, err := srv.UseTarget(other).GetServer()
			requests[i] = peerRequest{member: member, other: other, err: err}
		})
	}

	wg.Wait()

	return requests
}

// peerRequest is member's request to other and how it ended, or with other "" the failed connection to member itself.
type peerRequest struct {
	member string
	other  string
	err    error
}

// undialed reports whether r, a failure, is that this machine can't dial the member, and not what the member answered.
func (r peerRequest) undialed() bool {
	return r.other == "" && !api.StatusErrorCheck(r.err) && undialed(r.err)
}

// failures are the requests that failed, without the connection to a member this machine can't dial and another member reached.
func failures(requests []peerRequest) peerFailures {
	reached := map[string]bool{}

	for _, r := range requests {
		if r.err == nil {
			reached[r.other] = true
		}
	}

	var failed peerFailures

	for _, r := range requests {
		if r.err != nil && (!r.undialed() || !reached[r.member]) {
			failed = append(failed, r)
		}
	}

	return failed
}

// peerFailures is the error of AskPeers when members don't reach each other: its requests that failed, one or more.
type peerFailures []peerRequest

// Error is each failure on a line of its own, named by its nodes.
func (f peerFailures) Error() string {
	lines := make([]string, len(f))

	for i, r := range f {
		if r.other == "" {
			lines[i] = fmt.Sprintf("%s: %v", r.member, r.err)
		} else {
			lines[i] = fmt.Sprintf("%s to %s: %v", r.member, r.other, r.err)
		}
	}

	return strings.Join(lines, "\n")
}

// Unwrap gives the errors of the requests.
func (f peerFailures) Unwrap() []error {
	errs := make([]error, len(f))
	for i, r := range f {
		errs[i] = r.err
	}

	return errs
}

// Unreached names, sorted, the members that don't reach the others by err, an error of AskPeers: those in every failure, or all that a failure names when none is in every one. It is empty for an error that names no member.
func Unreached(err error) []string {
	failed, _ := errors.AsType[peerFailures](err)
	in := map[string]int{} // how many failures name each member

	for _, r := range failed {
		in[r.member]++

		if r.other != "" {
			in[r.other]++
		}
	}

	named := slices.Sorted(maps.Keys(in))
	inEvery := slices.DeleteFunc(slices.Clone(named), func(member string) bool { return in[member] < len(failed) })

	if len(inEvery) == 0 {
		return named
	}

	return inEvery
}
