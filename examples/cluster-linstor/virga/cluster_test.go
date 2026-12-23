//go:build virga

package main

import (
	"fmt"
	"testing"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/harness"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/seam"
	"hosaka.cc/virga/tofu"
)

// TestAppRunsOnLINSTOR starts from the cluster with LINSTOR up, applies the root and moves the app.
func TestAppRunsOnLINSTOR(t *testing.T) {
	c := harness.Start(t, setup, cluster.Clustered, nil)

	c.Eventually(t, linstor.ControllerAnswers)
	for _, member := range []string{"node-1", "node-2", "node-3"} {
		c.Eventually(t, linstor.SatelliteOnline(member))
	}

	c.Do(t, tofu.Apply.With(tofu.ApplyArgs{}))
	c.Check(t, appRunsOn("node-2"))
	c.Eventually(t, linstor.Synced)
	c.Check(t, linstor.Agrees)

	c.Placement(t, func(p *seam.Placement) { p.Set("app_member", "node-3") })
	c.Do(t, tofu.Apply.With(tofu.ApplyArgs{}))
	c.Check(t, appRunsOn("node-3"))
	c.Eventually(t, linstor.Synced)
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

		if apps[0].Member != member || apps[0].Status != "Running" {
			return fmt.Errorf("app is %s on %s, want Running on %s", apps[0].Status, apps[0].Member, member)
		}

		return nil
	}
}
