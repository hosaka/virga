package install

import (
	"context"
	"fmt"
	"slices"

	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/release"
)

// Offer has a mirror serve version as the newest release on its channel, Store.OfferChannel, and moves each node that isn't lost to it. The mirror serves until it is closed or ctx ends.
func Offer(ctx context.Context, e *env.Env, o Options, version string) (*release.Mirror, error) {
	_, err := o.Store.Ensure(ctx, version)
	if err != nil {
		return nil, err
	}

	channel, err := o.Store.OfferChannel(version)
	if err != nil {
		return nil, err
	}

	mirror, err := release.StartMirror(ctx, o.Store, version, channel, e.Gateway().String())
	if err != nil {
		return nil, err
	}

	err = offerNodes(ctx, e, o, version, mirror.URL(), channel)
	if err != nil {
		_ = mirror.Close()

		return nil, err
	}

	return mirror, nil
}

// offerNodes gives each of o's nodes that isn't lost the provider at url and channel.
func offerNodes(ctx context.Context, e *env.Env, o Options, version, url, channel string) error {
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

		err = a.offer(ctx, url, channel)
		if err != nil {
			return fmt.Errorf("offer %s: %w", node, err)
		}

		if o.Log != nil {
			_, _ = fmt.Fprintf(o.Log, "offer %s: takes %s from %s on channel %s\n", node, version, url, channel)
		}
	}

	return nil
}
