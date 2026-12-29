package incusos

import (
	"cmp"
	"context"
	"net/http"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

// PowerOff asks the IncusOS of node to power the machine off, with POST
// /1.0/system/:poweroff. Call it in the Do of a step. a is the action of the
// step, and c is the model that the plan is built from.
//
// PowerOff makes a client with [NodeClient] and sends the request with
// [Client.Do], so the error says what happened to the request. The node took
// the request when PowerOff returns nil. The node may have taken it when
// [AnswerLost] reports true for the error. When [ErrorAnswer] returns an answer
// for the error, that answer refused the request. An error is marked with
// [plan.Final] when the client can't be made and when the node itself answered
// with an error status.
func PowerOff(ctx context.Context, a *plan.Action, c *model.Cluster, node string) error {
	return post(ctx, a, c, node, "/1.0/system/:poweroff")
}

// RebootNode asks the IncusOS of node to reboot the machine, with POST
// /1.0/system/:reboot. It doesn't evacuate the node first, and it doesn't wait
// for the boot. Its arguments and its errors are those of [PowerOff].
func RebootNode(ctx context.Context, a *plan.Action, c *model.Cluster, node string) error {
	return post(ctx, a, c, node, "/1.0/system/:reboot")
}

// RestartIncus asks the IncusOS of node to restart the Incus of the node, with
// POST /1.0/applications/incus/:restart. Its arguments and its errors are those
// of [PowerOff].
func RestartIncus(ctx context.Context, a *plan.Action, c *model.Cluster, node string) error {
	return post(ctx, a, c, node, "/1.0/applications/incus/:restart")
}

// Journal returns the messages of the last entries that the journal of node has
// for unit in the current boot, as [Client.Journal] does. Call it where a plan
// gives you an action a, such as in the Do of a step. c is the model that the
// plan is built from.
func Journal(ctx context.Context, a *plan.Action, c *model.Cluster, node, unit string, entries int) ([]string, error) {
	client, err := clientOf(a, c, node)
	if err != nil {
		return nil, err
	}

	return client.Journal(ctx, unit, entries)
}

// BootsAnother reports whether node staged another release than the release
// that it runs. If so, it returns the staged release, which the node starts at
// its next boot, and true. It returns "" and false when no other release is
// staged, and when node wasn't read.
//
// It panics when c has no part of this module.
func BootsAnother(c *model.Cluster, node string) (next string, ok bool) {
	n, err := readOf(c, node)
	if err != nil || n.NextRelease == "" || n.NextRelease == n.Release {
		return "", false
	}

	return n.NextRelease, true
}

// Staged returns the release that node starts at its next boot. That is the
// release that the node staged, or the release that it runs when none is
// staged. It returns "" when node wasn't read.
//
// It panics when c has no part of this module.
func Staged(c *model.Cluster, node string) string {
	n, err := readOf(c, node)
	if err != nil {
		return ""
	}

	return cmp.Or(n.NextRelease, n.Release)
}

// post sends node a POST of path without a body.
func post(ctx context.Context, a *plan.Action, c *model.Cluster, node, path string) error {
	client, err := clientOf(a, c, node)
	if err != nil {
		return err
	}

	return client.Do(ctx, http.MethodPost, path, nil, nil)
}

// clientOf is a client for node's IncusOS API by the routes c gives it, held to the certificate the newest model has of a node that is no member.
func clientOf(a *plan.Action, c *model.Cluster, node string) (*Client, error) {
	client, err := NodeClient(a.To(c, node), c, node)
	if err != nil {
		return nil, plan.Final(err)
	}

	return client, nil
}
