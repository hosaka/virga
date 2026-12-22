package install

import (
	"context"
	"fmt"
	"slices"

	"hosaka.cc/virga/env"
	"hosaka.cc/virga/release"
)

// Offer has a mirror serve version as the newest release on stable and moves each node that isn't lost to it, SPEC 5.3. The mirror serves until it is closed or ctx ends.
func Offer(ctx context.Context, e *env.Env, o Options, version string) (*release.Mirror, error) {
	idx, err := o.Store.Ensure(ctx, version)
	if err != nil {
		return nil, err
	}

	err = checkNewest(idx, version)
	if err != nil {
		return nil, err
	}

	mirror, err := release.StartMirror(ctx, o.Store, version, "", e.Gateway().String())
	if err != nil {
		return nil, err
	}

	err = offerNodes(ctx, e, o, version, mirror.URL())
	if err != nil {
		_ = mirror.Close()

		return nil, err
	}

	return mirror, nil
}

// offerNodes gives each of o's nodes that isn't lost the provider at url and the channel stable.
func offerNodes(ctx context.Context, e *env.Env, o Options, version, url string) error {
	lost, err := e.Lost()
	if err != nil {
		return err
	}

	for _, node := range o.nodes(e) {
		if slices.Contains(lost, node) {
			continue
		}

		a, err := newNodeAPI(e.NodeAddress(node).Addr(), e.ClientCertificate, e.ClientKey, o.Wrap)
		if err != nil {
			return err
		}

		err = a.offer(ctx, url, release.StableChannel)
		if err != nil {
			return fmt.Errorf("offer %s: %w", node, err)
		}

		if o.Log != nil {
			_, _ = fmt.Fprintf(o.Log, "offer %s: takes %s from %s on channel %s\n", node, version, url, release.StableChannel)
		}
	}

	return nil
}

// checkNewest refuses a release that isn't the newest on stable in its stored index, which a node on stable would never take.
func checkNewest(idx *release.Index, version string) error {
	newest, ok := idx.Newest(release.StableChannel)
	if !ok {
		return fmt.Errorf("release %s isn't on stable in its stored index, which has no stable release, so no node would take it", version)
	}

	if newest != version {
		return fmt.Errorf("release %s isn't the newest stable release in its stored index, %s is, so no node would take it", version, newest)
	}

	return nil
}
