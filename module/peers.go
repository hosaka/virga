package module

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/model"
)

// AskPeers has every member the cluster lists pass GET /1.0 to every other at once, each within RequestTimeout, and is every failure, named by its nodes. The members of except are neither asked nor asked for. A member whose own address can't be dialed is passed over when another reached it. When none can be dialed, the address the member list came from passes the request to each of them, but for the address of a member of except.
func (t *Target) AskPeers(ctx context.Context, except ...string) error {
	failed, _, err := t.askPeers(ctx, func(*model.Cluster) []string { return except }, except)
	if err != nil {
		return err
	}

	return failed.err()
}

// AskPeer is AskPeers among member and each other member that is Online, without the failures between two others. The address the member list came from is asked through whichever member's it is.
func (t *Target) AskPeer(ctx context.Context, member string) error {
	failed, answered, err := t.askPeers(ctx, func(c *model.Cluster) []string { return notOnlineBeside(c, member) }, nil)
	if err != nil {
		return err
	}

	// A member that couldn't be asked may not reach member.
	return slices.DeleteFunc(failed, func(r peerRequest) bool {
		asked := cmp.Or(r.member, answered)

		return r.other != "" && asked != member && r.other != member
	}).err()
}

// notOnlineBeside are the members of c other than member that aren't Online.
func notOnlineBeside(c *model.Cluster, member string) []string {
	var names []string

	for name, m := range c.Members {
		if name != member && m.Status != model.Online {
			names = append(names, name)
		}
	}

	return names
}

// askPeers are the failed requests of AskPeers, with the members leftOut names neither asked nor asked for and no request through the address of one of notThrough. answered is the member that gave the list. Its error is that nothing could be asked.
func (t *Target) askPeers(ctx context.Context, leftOut func(c *model.Cluster) []string, notThrough []string) (failed peerFailures, answered string, err error) {
	c, answered, reads := t.readCore(ctx)

	switch {
	case c.MembersUnread != "":
		return nil, "", errors.Join(model.ErrMembersUnread, noMember(reads))
	case c.Server == nil:
		return nil, "", errors.Join(ErrNoCluster, noMember(reads))
	}

	except := leftOut(c)
	members := slices.DeleteFunc(slices.Sorted(maps.Keys(c.Members)), func(name string) bool { return slices.Contains(except, name) })
	if len(members) < 2 {
		return nil, answered, nil
	}

	requests := t.askEach(ctx, c, members)
	if noneDialed(requests) && !slices.Contains(notThrough, answered) {
		requests = t.askOthers(ctx, "", c.Server.Address, members)
	}

	return failures(requests), answered, nil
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

// askEach has each of members, at its own address in c, pass GET /1.0 to every other at once.
func (t *Target) askEach(ctx context.Context, c *model.Cluster, members []string) []peerRequest {
	asked := make([][]peerRequest, len(members))

	var wg sync.WaitGroup

	for i, member := range members {
		others := slices.Delete(slices.Clone(members), i, i+1)

		wg.Go(func() {
			asked[i] = t.askOthers(ctx, member, c.Nodes[member].Address, others)
		})
	}

	wg.Wait()

	return slices.Concat(asked...)
}

// askOthers has member, or with "" whichever answers, at address pass GET /1.0 to each of others at once, all within RequestTimeout. It is the connection to address alone when that failed.
func (t *Target) askOthers(ctx context.Context, member, address string, others []string) []peerRequest {
	ctx, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()

	srv, err := t.Incus(ctx, "https://"+address)
	if err != nil {
		return []peerRequest{{member: member, address: address, err: err}}
	}

	requests := make([]peerRequest, len(others))

	var wg sync.WaitGroup

	for i, other := range others {
		wg.Go(func() {
			_, _, err := srv.UseTarget(other).GetServer()
			requests[i] = peerRequest{member: member, address: address, other: other, err: err}
		})
	}

	wg.Wait()

	return requests
}

// peerRequest is a request passed on to a member and how it ended, or the failed connection to the one that was to pass it on.
type peerRequest struct {
	member  string // that was asked, "" for an address that isn't known as one member's
	address string // that was asked
	other   string // the member the request was for, "" for the connection
	err     error
}

// undialed reports whether r is a connection this machine couldn't dial, and not one that was answered.
func (r peerRequest) undialed() bool {
	return r.other == "" && !api.StatusErrorCheck(r.err) && undialed(r.err)
}

// noneDialed reports whether this machine could dial none of the members that requests asked.
func noneDialed(requests []peerRequest) bool {
	for _, r := range requests {
		if !r.undialed() {
			return false
		}
	}

	return true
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

// peerFailures is the error of AskPeers and AskPeer when members don't reach each other: its requests that failed, one or more.
type peerFailures []peerRequest

// err is f as an error, nil when no request failed.
func (f peerFailures) err() error {
	if len(f) == 0 {
		return nil
	}

	return f
}

// Error is each failure on a line of its own, named by its nodes.
func (f peerFailures) Error() string {
	lines := make([]string, len(f))

	for i, r := range f {
		asked := cmp.Or(r.member, r.address)

		if r.other == "" {
			lines[i] = fmt.Sprintf("%s: %v", asked, r.err)
		} else {
			lines[i] = fmt.Sprintf("%s to %s: %v", asked, r.other, r.err)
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

// named are the members in every one of f, or all that f names when none is in every one.
func (f peerFailures) named() []string {
	in := map[string]int{} // how many failures name each member

	for _, r := range f {
		in[r.member]++
		in[r.other]++
	}

	delete(in, "") // an address or a connection names one member or none

	named := slices.Collect(maps.Keys(in))
	inEvery := slices.DeleteFunc(slices.Clone(named), func(member string) bool { return in[member] < len(f) })

	if len(inEvery) == 0 {
		return named
	}

	return inEvery
}

// Unreached names, sorted, the members that don't reach the others by err, an error of AskPeers or AskPeer: those that couldn't be asked themselves, and of the failures that name none of these the members in every one, or all they name when none is in every one. It is empty for an error that names no member.
func Unreached(err error) []string {
	failed, _ := errors.AsType[peerFailures](err)

	var unasked []string

	for _, r := range failed {
		if r.other == "" && r.member != "" {
			unasked = append(unasked, r.member)
		}
	}

	rest := slices.DeleteFunc(slices.Clone(failed), func(r peerRequest) bool {
		return slices.Contains(unasked, r.member) || slices.Contains(unasked, r.other)
	})

	return slices.Sorted(slices.Values(slices.Concat(unasked, rest.named())))
}
