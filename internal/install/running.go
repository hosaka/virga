package install

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"hosaka.cc/virga/internal/env"
)

// ErrReleasesDiffer means the nodes of an environment that answer run more than one release.
var ErrReleasesDiffer = errors.New("the nodes run more than one release")

// releasesDiffer is ErrReleasesDiffer of two nodes, with a text of its own.
type releasesDiffer struct {
	text string
}

func (r *releasesDiffer) Error() string {
	return r.text
}

func (r *releasesDiffer) Unwrap() error {
	return ErrReleasesDiffer
}

// Running is the release the nodes report that aren't lost, whose machines run and that aren't except, "" when none answers. Nodes that report two releases are ErrReleasesDiffer.
func Running(ctx context.Context, e *env.Env, o Options, except string) (string, error) {
	lost, err := e.Lost()
	if err != nil {
		return "", err
	}

	var first, release string

	for _, n := range e.Topology.Nodes {
		if n.Name == except || slices.Contains(lost, n.Name) {
			continue
		}

		version, err := reported(ctx, e, o, n.Name)
		if err != nil {
			return "", err
		}

		switch {
		case version == "":
		case release == "":
			first, release = n.Name, version
		case version != release:
			return "", &releasesDiffer{fmt.Sprintf("%s runs %s and %s runs %s, finish the update before a reinstall", first, release, n.Name, version)}
		}
	}

	return release, nil
}

// reported is the release node reports, "" when its machine doesn't run or it doesn't answer.
func reported(ctx context.Context, e *env.Env, o Options, node string) (string, error) {
	running, err := e.Machine(node).Running()
	if err != nil || !running {
		return "", err
	}

	a, err := newNodeAPI(e.NodeAddress(node).Addr(), e.ClientCertificate, e.ClientKey, o.Wrap)
	if err != nil {
		return "", err
	}

	version, _, err := a.system(ctx)
	if err == nil {
		return version, nil
	}

	if o.Log != nil {
		_, _ = fmt.Fprintf(o.Log, "%s: doesn't say which release it runs: %v\n", node, err)
	}

	return "", ctx.Err()
}
