//go:build virga

package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/harness"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/seam"
	"hosaka.cc/virga/tofu"
)

// markerFile is a member's file whose text is written into the grown part of the volume.
const markerFile = "/etc/machine-id"

// growth is how many KiB a DRBD device gains when it is resized to all of its disk.
const growth = 8

// TestUpdateMovesLINSTOR updates the cluster from the release UPDATE_FROM names to the one VIRGA_RELEASE names, and the controller with it, then reboots the controller's member alone. The app's volume has grown before, and keeps its size through every reboot.
func TestUpdateMovesLINSTOR(t *testing.T) {
	from, to := os.Getenv("UPDATE_FROM"), os.Getenv("VIRGA_RELEASE")
	if from == "" || to == "" {
		t.Skip("UPDATE_FROM and VIRGA_RELEASE name the release to update from and the one to update to")
	}

	t.Setenv("VIRGA_RELEASE", from)

	c := harness.Start(t, setup, platform, nil)
	volume := growAppVolume(t, c)
	before := controllerOf(t, c)

	c.Offer(t, to)
	coming := comingLINSTOR(t, c)
	c.Do(t, incusos.Update.With(incusos.UpdateArgs{}))

	c.Check(t, everyMemberRuns(to))

	after := controllerOf(t, c)
	if after.Version == before.Version {
		t.Logf("LINSTOR's version didn't change, both releases have %s", after.Version)
	} else {
		t.Logf("LINSTOR's version changed from %s to %s", before.Version, after.Version)
	}

	if after.Version != coming {
		t.Fatalf("LINSTOR's controller has %s, want the %s that the status named before the update", after.Version, coming)
	}

	requireSatellites(t, c, coming)
	volume.requireKept(t, c)
	c.Check(t, controllerRunsOn(before.Member))

	boot := bootOf(t, c, before.Member)

	c.Do(t, incusos.Reboot.With(incusos.RebootArgs{Member: before.Member}))

	if bootOf(t, c, before.Member) == boot {
		t.Fatalf("%s still has the boot it had before its reboot, %s", before.Member, boot)
	}

	volume.requireKept(t, c)
	c.Check(t, controllerRunsOn(before.Member))
}

// TestPowerOffKeepsAGrownVolume grows the device of the app's volume over the size LINSTOR has of it, then powers the cluster off and on. The device keeps its size and what was written past the old one, the app runs again, and the controller wasn't stopped as an app.
func TestPowerOffKeepsAGrownVolume(t *testing.T) {
	c := harness.Start(t, setup, platform, nil)
	volume := growAppVolume(t, c)
	before := newestPowerOn(t, c)

	c.PowerCycle(t)

	volume.requireKept(t, c)

	c.Check(t, func(m *model.Cluster) error {
		if cluster.From(m).Kept != nil {
			return errors.New("the list of the apps the power-off stopped is left")
		}

		return nil
	})

	after := newestPowerOn(t, c)
	if after.ID == before.ID {
		t.Fatalf("the power cycle left no record of its power-on, the newest is %q", after.ID)
	}

	kept := keptByPowerOff(t, c, after)
	if len(kept.Stopped) != 1 || kept.Stopped[0].Name != "app" || !slices.Equal(kept.Infrastructure, []cluster.KeptInstance{{Project: "default", Name: "linstor-controller"}}) {
		t.Fatalf("the power-off kept %+v, want app as the one it stopped and linstor-controller as the infrastructure it left running", kept)
	}
}

// TestAppRunsOnLINSTOR starts from the root applied to the cluster with LINSTOR up, and moves the app. The app runs on LINSTOR on either member, each time on a new volume, since the move replaces the instance.
func TestAppRunsOnLINSTOR(t *testing.T) {
	c := harness.Start(t, setup, platform, nil)

	// Incus tries a pool again that it couldn't mount at its start, so a pool can be Unavailable right after a power-on.
	for _, member := range []string{"node-1", "node-2", "node-3"} {
		c.Eventually(t, cluster.PoolsCreatedOn(member))
	}

	c.Check(t, cluster.Healthy)
	c.Eventually(t, linstor.ControllerAnswers)
	for _, member := range []string{"node-1", "node-2", "node-3"} {
		c.Eventually(t, linstor.SatelliteOnline(member))
	}

	requireAppOn(t, c, "node-2")

	c.Placement(t, func(p *seam.Placement) { p.Set("app_member", "node-3") })
	c.Do(t, tofu.Apply.With(tofu.ApplyArgs{}))
	requireAppOn(t, c, "node-3")
}

// grownVolume is the app's volume once its device grew over the size LINSTOR has of it.
type grownVolume struct {
	linstor.VolumeDefinition

	app    string // the member the app runs on, which has no disk of the volume
	marker string // what the grown part starts with
}

// growAppVolume grows the device of the app's volume over the size LINSTOR has of it, with the app on the member without a disk of it, where a stop alone takes the device back. A write to LINSTOR does too, so none may come before the operation under test.
func growAppVolume(t *testing.T, c *harness.Cluster) grownVolume {
	t.Helper()

	requireAppOn(t, c, "node-2")

	_, replicas := appVolume(t, c)
	member := nodeOf(t, replicas, true)

	if member != "node-2" {
		moveApp(t, c, member)
		requireAppOn(t, c, member)
	}

	volume, replicas := appVolume(t, c)
	if nodeOf(t, replicas, true) != member {
		t.Fatalf("the app's volume has a disk on %s, want the app on the member without one: %+v", member, replicas)
	}

	onMember(t, c, nodeOf(t, replicas, false), "drbdsetup", "resize", strconv.Itoa(volume.Minor))
	c.Check(t, appVolumeGrew)

	g := grownVolume{VolumeDefinition: volume, app: member, marker: onMember(t, c, member, "cat", markerFile)}
	onMember(t, c, member, "dd", "if="+markerFile, "of="+g.device(), "bs=512", "seek="+g.oldEnd(), "conv=notrunc,fsync")

	return g
}

// device is the volume's DRBD device on every member.
func (g grownVolume) device() string { return fmt.Sprintf("/dev/drbd%d", g.Minor) }

// oldEnd is the first sector of 512 bytes past the size LINSTOR has of the volume.
func (g grownVolume) oldEnd() string { return strconv.FormatInt(2*g.SizeKiB, 10) }

// requireKept fails the test unless the app runs where it ran, and its volume lost its exact size alone: the device has the size it grew to on every member and what was written past the old one.
func (g grownVolume) requireKept(t *testing.T, c *harness.Cluster) {
	t.Helper()

	requireAppOn(t, c, g.app)
	c.Check(t, linstor.NoDrift)

	volume, replicas := appVolume(t, c)
	if volume.Exact {
		t.Fatal("the app's volume still has its exact size")
	}

	for _, replica := range replicas {
		size := onMember(t, c, replica.Node, "cat", fmt.Sprintf("/sys/block/drbd%d/size", g.Minor))
		if size != strconv.FormatInt(2*(g.SizeKiB+growth), 10) {
			t.Fatalf("the device of the app's volume has %s sectors of 512 bytes on %s, want %d KiB over its %d", size, replica.Node, growth, g.SizeKiB)
		}
	}

	read := strings.TrimRight(onMember(t, c, g.app, "dd", "if="+g.device(), "bs=512", "skip="+g.oldEnd(), "count=1"), "\n\x00")
	if read != g.marker {
		t.Fatalf("the grown part of the app's volume starts with %q, want the %q written before", read, g.marker)
	}
}

// comingLINSTOR is the LINSTOR version that linstor's status says the next update brings or leaves.
func comingLINSTOR(t *testing.T, c *harness.Cluster) string {
	t.Helper()

	next := c.Status(t, linstor.Module{}).Text("next update")
	if len(next) != 1 {
		t.Fatalf("linstor's status has the next update lines %q, want one", next)
	}

	rest, brings := strings.CutPrefix(next[0], "brings LINSTOR ")
	if brings && !strings.Contains(rest, "the module controller upgrades it") {
		t.Fatalf("the next update %q doesn't say that the module controller upgrades it", next[0])
	}

	if !brings {
		var leaves bool

		rest, leaves = strings.CutPrefix(next[0], "leaves LINSTOR at ")
		if !leaves {
			t.Fatalf("the next update %q names no LINSTOR version", next[0])
		}
	}

	version, _, _ := strings.Cut(rest, " ")

	return strings.TrimSuffix(version, ",")
}

// requireSatellites fails the test unless linstor's status has the version as the SATELLITE of every node.
func requireSatellites(t *testing.T, c *harness.Cluster, version string) {
	t.Helper()

	status := c.Status(t, linstor.Module{})
	column := slices.Index(status.Header, "SATELLITE")
	if column < 0 || len(status.Rows) == 0 {
		t.Fatalf("linstor's status has %q and %d rows, want a row for each node with SATELLITE", status.Header, len(status.Rows))
	}

	for _, row := range status.Rows {
		if row[column] != version {
			t.Fatalf("linstor's status has %q with the row %q, want the SATELLITE %s", status.Header, row, version)
		}
	}
}

// controllerOf is LINSTOR's controller, with the version and the member it runs on.
func controllerOf(t *testing.T, c *harness.Cluster) (controller linstor.Controller) {
	t.Helper()

	c.Check(t, func(m *model.Cluster) error {
		controller = linstor.From(m).Controller
		if controller.Version == "" || controller.Member == "" {
			return fmt.Errorf("LINSTOR's controller is %+v, want its version and its member known", controller)
		}

		return nil
	})

	return controller
}

// controllerRunsOn holds when LINSTOR's controller answers from an instance on the member.
func controllerRunsOn(member string) model.Check {
	return func(c *model.Cluster) error {
		controller := linstor.From(c).Controller
		if controller.Member != member {
			return fmt.Errorf("LINSTOR's controller %s runs on %q, want %s", controller.Instance, controller.Member, member)
		}

		return linstor.ControllerAnswers(c)
	}
}

// bootOf is the kernel's id of the member's boot.
func bootOf(t *testing.T, c *harness.Cluster, member string) (boot string) {
	t.Helper()

	c.Check(t, func(m *model.Cluster) error {
		boot = incusos.From(m).Nodes[member].BootID
		if boot == "" {
			return fmt.Errorf("%s gives no id of its boot", member)
		}

		return nil
	})

	return boot
}

// everyMemberRuns holds when every member runs the release, its satellite is that release's, online and pinned, and the controller has the satellites' version.
func everyMemberRuns(release string) model.Check {
	return func(c *model.Cluster) error {
		version, err := linstor.StagedVersion(c)
		if err != nil {
			return err
		}

		controller := linstor.From(c).Controller
		if controller.Version != version {
			return fmt.Errorf("LINSTOR's controller is %q, want the satellites' %s", controller.Version, version)
		}

		for _, member := range slices.Sorted(maps.Keys(c.Members)) {
			node := incusos.From(c).Nodes[member]
			satellite := node.Applications["incus-linstor"]

			if node.Release != release || satellite.Version != release || !satellite.Pinned {
				return fmt.Errorf("%s runs %s with the satellite of %s, pinned %t, want both of %s and the satellite pinned", member, node.Release, satellite.Version, satellite.Pinned, release)
			}

			err = linstor.SatelliteOnline(member)(c)
			if err != nil {
				return err
			}
		}

		return nil
	}
}

// moveApp stops the app, has Incus move it to member and starts it there. Its pool is on every member, so it keeps its volume and the volume its disks, where a placement edit would make a new one.
func moveApp(t *testing.T, c *harness.Cluster, member string) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()

	target := c.Target()

	srv, err := target.Incus(ctx, "https://"+target.Addresses[member])
	if err != nil {
		t.Fatal(err)
	}

	wait := func(what string, op incus.Operation, err error) {
		t.Helper()

		if err == nil {
			err = op.WaitContext(ctx)
		}

		if err != nil {
			t.Fatalf("%s app: %v", what, err)
		}
	}

	op, err := srv.UpdateInstanceState("app", api.InstanceStatePut{Action: "stop", Timeout: -1}, "")
	wait("stopping", op, err)

	op, err = srv.UseTarget(member).MigrateInstance("app", api.InstancePost{Name: "app", Migration: true})
	wait("moving", op, err)

	op, err = srv.UpdateInstanceState("app", api.InstanceStatePut{Action: "start", Timeout: -1}, "")
	wait("starting", op, err)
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

		if apps[0].Member != member || !cluster.IsRunning(apps[0].Status) {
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

// appVolume is the definition of the app's volume and its replicas.
func appVolume(t *testing.T, c *harness.Cluster) (volume linstor.VolumeDefinition, replicas []linstor.Replica) {
	t.Helper()

	c.Check(t, func(m *model.Cluster) (err error) {
		volume, replicas, err = appVolumeOf(m)

		return err
	})

	return volume, replicas
}

// appVolumeOf is what appVolume gives, of the model c.
func appVolumeOf(c *model.Cluster) (linstor.VolumeDefinition, []linstor.Replica, error) {
	resource, err := appResource(c)
	if err != nil {
		return linstor.VolumeDefinition{}, nil, err
	}

	volumes := linstor.From(c).Volumes

	at := slices.IndexFunc(volumes, func(v linstor.VolumeDefinition) bool { return v.Resource == resource.Name })
	if at < 0 {
		return linstor.VolumeDefinition{}, nil, errors.New("LINSTOR has no definition of the app's volume")
	}

	return volumes[at], resource.Replicas, nil
}

// nodeOf is the first node of replicas whose replica is diskless, or the first with a disk.
func nodeOf(t *testing.T, replicas []linstor.Replica, diskless bool) string {
	t.Helper()

	at := slices.IndexFunc(replicas, func(r linstor.Replica) bool { return r.Diskless == diskless })
	if at < 0 {
		t.Fatalf("no replica of the app's volume has diskless %t: %+v", diskless, replicas)
	}

	return replicas[at].Node
}

// onMember runs a command on the member's machine and is what it prints.
func onMember(t *testing.T, c *harness.Cluster, member string, argv ...string) string {
	t.Helper()

	out, err := c.Exec(t.Context(), member, argv...)
	if err != nil {
		t.Fatal(err)
	}

	return strings.TrimSpace(out)
}

// newestPowerOn is the record of the cluster's last power-on, empty when it has none.
func newestPowerOn(t *testing.T, c *harness.Cluster) harness.Record {
	t.Helper()

	list := c.Records(t)

	at := slices.IndexFunc(list, func(r harness.Record) bool { return r.Operation == "cluster.poweron" })
	if at < 0 {
		return harness.Record{}
	}

	return list[at]
}

// keptByPowerOff is the list a power-off kept, which powerOn, the record of the power-on after it, has in its model.
func keptByPowerOff(t *testing.T, c *harness.Cluster, powerOn harness.Record) cluster.Kept {
	t.Helper()

	kept := cluster.From(c.RecordedModel(t, powerOn.ID)).Kept
	if kept == nil {
		t.Fatal("the power-on found no list of the apps the power-off stopped")
	}

	return *kept
}
