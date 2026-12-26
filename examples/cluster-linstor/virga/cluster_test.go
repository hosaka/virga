//go:build virga

package main

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/harness"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/seam"
	"hosaka.cc/virga/tofu"
)

// growth is how many KiB a DRBD device gains when it is resized to all of its disk.
const growth = 8

// TestPowerOffKeepsAGrownVolume grows the device of the app's volume over the size LINSTOR has of it, then powers the cluster off and on. The device keeps its size, the app runs again, and the controller wasn't stopped as an app.
func TestPowerOffKeepsAGrownVolume(t *testing.T) {
	c := harness.Start(t, setup, platform, nil)
	requireAppOn(t, c, "node-2")

	var (
		volume linstor.VolumeDefinition
		member string // one with a disk of the volume
	)

	c.Check(t, func(m *model.Cluster) (err error) {
		volume, member, err = appVolume(m)

		return err
	})

	// The power-off follows at once, since LINSTOR takes the device back when it next writes the volume's configuration.
	onMember(t, c, member, "drbdsetup", "resize", strconv.Itoa(volume.Minor))
	c.Check(t, appVolumeGrew)

	c.PowerCycle(t)

	requireAppOn(t, c, "node-2")
	c.Check(t, linstor.NoDrift)

	c.Check(t, func(m *model.Cluster) error {
		v, _, err := appVolume(m)

		switch {
		case err != nil:
			return err
		case v.Exact:
			return errors.New("the app's volume still has its exact size")
		case cluster.From(m).Kept != nil:
			return errors.New("the list of the apps the power-off stopped is left")
		}

		return nil
	})

	size := onMember(t, c, member, "cat", fmt.Sprintf("/sys/block/drbd%d/size", volume.Minor))
	if size != strconv.FormatInt(2*(volume.SizeKiB+growth), 10) {
		t.Fatalf("the device of the app's volume has %s sectors of 512 bytes on %s, want %d KiB over its %d", size, member, growth, volume.SizeKiB)
	}

	kept := keptByPowerOff(t, c)
	if len(kept.Stopped) != 1 || kept.Stopped[0].Name != "app" || !slices.Equal(kept.Infrastructure, []cluster.KeptInstance{{Project: "default", Name: "linstor-controller"}}) {
		t.Fatalf("the power-off kept %+v, want app as the one it stopped and linstor-controller as the infrastructure it left running", kept)
	}
}

// TestAppRunsOnLINSTOR starts from the root applied to the cluster with LINSTOR up, and moves the app. The app runs on LINSTOR on either member, each time on a new volume, since the move replaces the instance.
func TestAppRunsOnLINSTOR(t *testing.T) {
	c := harness.Start(t, setup, platform, nil)

	c.Eventually(t, linstor.ControllerAnswers)
	for _, member := range []string{"node-1", "node-2", "node-3"} {
		c.Eventually(t, linstor.SatelliteOnline(member))
	}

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
		resource, err := appResource(c)
		if err != nil {
			return err
		}

		var users []string

		for _, replica := range resource.Replicas {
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

// appVolumeGrew holds when linstor.NoDrift fails on the app's volume for the growth of its device.
func appVolumeGrew(c *model.Cluster) error {
	want := fmt.Sprintf("the device of containers/incus-volume-app is %d KiB larger than its exact size", growth)

	err := linstor.NoDrift(c)
	if err == nil || err.Error() != want {
		return fmt.Errorf("linstor.NoDrift gives %v, want %s", err, want)
	}

	return nil
}

// appResource is the app's volume with its replicas, as LINSTOR has them.
func appResource(c *model.Cluster) (linstor.Resource, error) {
	state := linstor.From(c)
	if state.Unread != "" {
		return linstor.Resource{}, fmt.Errorf("LINSTOR's lists weren't read: %s", state.Unread)
	}

	at := slices.IndexFunc(state.Resources, func(r linstor.Resource) bool {
		return r.IncusType == "containers" && r.IncusName == "incus-volume-app"
	})
	if at < 0 {
		return linstor.Resource{}, errors.New("LINSTOR has no volume of the app")
	}

	return state.Resources[at], nil
}

// appVolume is the definition of the app's volume, and a member with a disk of it.
func appVolume(c *model.Cluster) (linstor.VolumeDefinition, string, error) {
	resource, err := appResource(c)
	if err != nil {
		return linstor.VolumeDefinition{}, "", err
	}

	volumes := linstor.From(c).Volumes
	defined := slices.IndexFunc(volumes, func(v linstor.VolumeDefinition) bool { return v.Resource == resource.Name })
	stored := slices.IndexFunc(resource.Replicas, func(r linstor.Replica) bool { return !r.Diskless })

	if defined < 0 || stored < 0 {
		return linstor.VolumeDefinition{}, "", errors.New("LINSTOR has no definition or no disk of the app's volume")
	}

	return volumes[defined], resource.Replicas[stored].Node, nil
}

// onMember runs a command on the member's machine and is what it prints.
func onMember(t *testing.T, c *harness.Cluster, member string, argv ...string) string {
	t.Helper()

	out, err := c.Env().Machine(member).Exec(t.Context(), argv...)
	if err != nil {
		t.Fatal(err)
	}

	return strings.TrimSpace(out)
}

// keptByPowerOff is the list the last power-off kept, which the record of the power-on after it has in its model.
func keptByPowerOff(t *testing.T, c *harness.Cluster) cluster.Kept {
	t.Helper()

	records := runtime.OpenRecords("")

	list, err := records.List()
	if err != nil {
		t.Fatal(err)
	}

	at := slices.IndexFunc(list, func(r runtime.Record) bool { return r.Target == c.Env().Name && r.Operation == "cluster.poweron" })
	if at < 0 {
		t.Fatal("no power-on of the cluster has a record")
	}

	m, err := records.Model(list[at].ID, module.Codec(setup.Modules))
	if err != nil {
		t.Fatal(err)
	}

	kept := cluster.From(m).Kept
	if kept == nil {
		t.Fatal("the power-on found no list of the apps the power-off stopped")
	}

	return *kept
}
