// Package pick decides which releases a test run takes and what the run may delete from the release store.
package pick

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"

	"hosaka.cc/virga/release"
)

// Unbooted are the stable releases whose install ISO doesn't boot from a CD-ROM, on any machine.
var Unbooted = []string{
	"202612182214", // lxc/incus-os#1588, fixed in 202612192303. Remove it once upstream lists a newer stable.
}

// Run is what a test run takes.
type Run struct {
	// Channel is the channel the run tests.
	Channel string
	// Release is the release under test.
	Release string
	// Older is the newest stable release older than Release, "" when there is none.
	Older string

	// olderErr is why Older couldn't be told, which Pair reports.
	olderErr error
}

// For is the run of the release want names, of the newest release on the store's channel that boots when want is empty.
func For(ctx context.Context, s *release.Store, want string) (Run, error) {
	var (
		r   Run
		err error
	)

	if want == "" {
		r.Channel = cmp.Or(s.Channel, release.StableChannel)
		r.Release, err = newest(ctx, s, r.Channel)
	} else {
		r.Release = want
		r.Channel, err = channelOf(ctx, s, want)
	}

	if err != nil {
		return Run{}, err
	}

	// A run that needs one release works without the older one, so this fails Pair alone.
	r.Older, r.olderErr = s.StableBefore(ctx, r.Release, Unbooted)

	return r, nil
}

// newest is the newest release upstream lists on the store's channel that isn't in Unbooted.
func newest(ctx context.Context, s *release.Store, channel string) (string, error) {
	version, err := s.Resolve(ctx, "")
	if err != nil || !slices.Contains(Unbooted, version) {
		return version, err
	}

	idx, err := s.Fetch(ctx)
	if err != nil {
		return "", err
	}

	for _, v := range idx.On(channel) {
		if !slices.Contains(Unbooted, v) {
			return v, nil
		}
	}

	return "", fmt.Errorf("%s lists no release on channel %s that boots from a CD-ROM", s.Upstream, channel)
}

// channelOf is the channel of a named release: stable when it is on stable, else the first its index lists it on.
func channelOf(ctx context.Context, s *release.Store, version string) (string, error) {
	idx, err := s.Index(version)
	if errors.Is(err, fs.ErrNotExist) {
		idx, err = s.Fetch(ctx)
	}

	if err != nil {
		return "", err
	}

	u, ok := idx.Update(version)
	if !ok {
		return "", fmt.Errorf("release %s is neither upstream nor in the store at %s", version, s.Dir)
	}

	if slices.Contains(u.Channels, release.StableChannel) {
		return release.StableChannel, nil
	}

	if len(u.Channels) == 0 {
		return "", fmt.Errorf("release %s is on no channel in its index", version)
	}

	return u.Channels[0], nil
}

// Pair is the two releases of a test that needs an older and a newer one.
func (r Run) Pair() (older, newer string, err error) {
	if r.olderErr != nil {
		return "", "", r.olderErr
	}

	if r.Older == "" {
		return "", "", fmt.Errorf("release %s has no stable release older than it, upstream or in the store, so a test that needs two releases can't run", r.Release)
	}

	return r.Older, r.Release, nil
}

// Prune is the stored releases a run that passed deletes, oldest first: on a run of another channel a stable release older than beforeOlder, any other on the run's channel older than oldestTaken.
func Prune(stored []release.Stored, r Run) []string {
	onChannel, onStable := oldestTaken(stored, r), beforeOlder(stored, r)

	var prune []string

	for _, s := range stored {
		var oldest string

		switch {
		case r.Channel != release.StableChannel && slices.Contains(s.Channels, release.StableChannel):
			oldest = onStable
		case slices.Contains(s.Channels, r.Channel):
			oldest = onChannel
		}

		if s.Version < oldest {
			prune = append(prune, s.Version)
		}
	}

	slices.Sort(prune)

	return prune
}

// oldestTaken is the oldest release the run took on its own channel.
func oldestTaken(stored []release.Stored, r Run) string {
	for _, s := range stored {
		if s.Version == r.Older && slices.Contains(s.Channels, r.Channel) {
			return r.Older
		}
	}

	return r.Release
}

// beforeOlder is the newest stored stable release older than the run's older one, "" when there is none.
func beforeOlder(stored []release.Stored, r Run) string {
	before := ""

	for _, s := range stored {
		if s.Version < r.Older && slices.Contains(s.Channels, release.StableChannel) {
			before = max(before, s.Version)
		}
	}

	return before
}
