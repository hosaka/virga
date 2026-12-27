//go:build virga

package main

import (
	"fmt"
	"testing"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/harness"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/seam"
	"hosaka.cc/virga/tofu"
)

// TestPlacementMovesTheApp starts from the root applied to the new cluster, then moves the app by its placement.
func TestPlacementMovesTheApp(t *testing.T) {
	c := harness.Start(t, setup, platform, nil)

	c.Check(t, cluster.Healthy)
	c.Check(t, appRunsOn("node-2"))

	c.Placement(t, func(p *seam.Placement) { p.Set("app_member", "node-3") })
	c.Do(t, tofu.Apply.With(tofu.ApplyArgs{}))

	c.Check(t, appRunsOn("node-3"))
}

// appRunsOn holds when the cluster has one instance named app, and it runs on the member.
func appRunsOn(member string) model.Check {
	return func(c *model.Cluster) error {
		state := cluster.From(c)
		if state.Unread != "" {
			return fmt.Errorf("the cluster's instances weren't read: %s", state.Unread)
		}

		var apps []cluster.Instance

		for _, i := range state.Instances {
			if i.Name == "app" {
				apps = append(apps, i)
			}
		}

		if len(apps) != 1 {
			return fmt.Errorf("the cluster has %d instances named app, want 1", len(apps))
		}

		if apps[0].Member != member || !cluster.IsRunning(apps[0].Status) {
			return fmt.Errorf("app is %s on %s, want Running on %s", apps[0].Status, apps[0].Member, member)
		}

		return nil
	}
}
