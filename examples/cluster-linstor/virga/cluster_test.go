//go:build virga

package main

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/harness"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/seam"
	"hosaka.cc/virga/tofu"
)

// TestAppRunsOnLINSTOR starts from the cluster with LINSTOR up, applies the root and moves the app. The app runs on LINSTOR on either member, each time on a new volume, since the move replaces the instance.
func TestAppRunsOnLINSTOR(t *testing.T) {
	c := harness.Start(t, setup, cluster.Clustered, nil)

	c.Eventually(t, linstor.ControllerAnswers)
	for _, member := range []string{"node-1", "node-2", "node-3"} {
		c.Eventually(t, linstor.SatelliteOnline(member))
	}

	c.Do(t, tofu.Apply.With(tofu.ApplyArgs{}))
	requireAppOn(t, c, "node-2")

	c.Placement(t, func(p *seam.Placement) { p.Set("app_member", "node-3") })
	c.Do(t, tofu.Apply.With(tofu.ApplyArgs{}))
	requireAppOn(t, c, "node-3")
}

// requireAppOn fails the test unless the app runs on member with its volume on LINSTOR, and LINSTOR is in sync and has what Incus has.
func requireAppOn(t *testing.T, c *harness.Cluster, member string) {
	t.Helper()

	c.Check(t, appRunsOn(member))
	c.Eventually(t, appVolumeUsedOn(member))
	c.Eventually(t, linstor.Synced)
	c.Check(t, linstor.Agrees)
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

// appVolumeUsedOn holds when LINSTOR has the volume of the container app, and the member alone uses it.
func appVolumeUsedOn(member string) model.Check {
	return func(c *model.Cluster) error {
		state := linstor.From(c)
		if state.Unread != "" {
			return fmt.Errorf("LINSTOR's lists weren't read: %s", state.Unread)
		}

		at := slices.IndexFunc(state.Resources, func(r linstor.Resource) bool {
			return r.IncusType == "containers" && r.IncusName == "incus-volume-app"
		})
		if at < 0 {
			return errors.New("LINSTOR has no volume of the app")
		}

		var users []string

		for _, replica := range state.Resources[at].Replicas {
			if replica.InUse != nil && *replica.InUse {
				users = append(users, replica.Node)
			}
		}

		if !slices.Equal(users, []string{member}) {
			return fmt.Errorf("the app's volume is in use on %q, want %s alone", users, member)
		}

		return nil
	}
}
