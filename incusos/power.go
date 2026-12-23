package incusos

import (
	"cmp"
	"context"
	"net/http"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

// PowerOff asks node's IncusOS to power the machine off, POST /1.0/system/:poweroff. The node was asked when it returns nil or an error AnswerLost reports.
func PowerOff(ctx context.Context, a *plan.Action, c *model.Cluster, node string) error {
	return post(ctx, a, c, node, "/1.0/system/:poweroff")
}

// RebootNode asks node's IncusOS to reboot the machine, POST /1.0/system/:reboot.
func RebootNode(ctx context.Context, a *plan.Action, c *model.Cluster, node string) error {
	return post(ctx, a, c, node, "/1.0/system/:reboot")
}

// RestartIncus asks node's IncusOS to restart its Incus, POST /1.0/applications/incus/:restart.
func RestartIncus(ctx context.Context, a *plan.Action, c *model.Cluster, node string) error {
	return post(ctx, a, c, node, "/1.0/applications/incus/:restart")
}

// Journal is the message of the last entries of unit's journal on node, in its current boot.
func Journal(ctx context.Context, a *plan.Action, c *model.Cluster, node, unit string, entries int) ([]string, error) {
	client, err := clientOf(a, c, node)
	if err != nil {
		return nil, err
	}

	return client.Journal(ctx, unit, entries)
}

// BootsAnother is the release node boots at its next power-on, when it was read and isn't the one it runs.
func BootsAnother(c *model.Cluster, node string) (next string, ok bool) {
	n, err := readOf(c, node)
	if err != nil || n.NextRelease == "" || n.NextRelease == n.Release {
		return "", false
	}

	return n.NextRelease, true
}

// Staged is the release node boots next: the one it staged, else the one it runs. "" when it wasn't read.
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
	client, err := NewClient(a.Target.To(cmp.Or(a.Target.Earlier, c), node), endpoint(a.Target, c, node))
	if err != nil {
		return nil, plan.Final(err)
	}

	return client, nil
}
