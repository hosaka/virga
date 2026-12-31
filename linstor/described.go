package linstor

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/model"
)

// Described is the check linstor.described, which virga linstor described runs.
// It passes when the linstor section of the topology describes what the cluster
// has of LINSTOR. It compares these parts of the [Settings]:
//
//   - Incus has the Pool, and its driver is linstor.
//   - Each member that Diskless doesn't list has the StoragePool in LINSTOR,
//     on the OSPool of its IncusOS. That IncusOS pool has the Drives and the
//     Layout of the section.
//   - Each member that Diskless lists has no storage pool in LINSTOR.
//   - The resource group of the Pool has the PlaceCount.
//
// Its error names each difference, on one line. It wraps
// [model.ErrWontRecover], because waiting changes neither the topology nor the
// cluster.
//
// Until virga linstor setup ran, Described compares nothing and fails. While
// Incus uses no controller, the error says to bring the controller and to run
// virga linstor setup. While LINSTOR doesn't list every member of the cluster
// as a node, the error names the members that it doesn't list, as that of
// [Synced] does.
//
// Described passes over what Virga couldn't read, and another check fails there.
// While the lists of the controller weren't read, that is everything. It
// compares nothing on a member that the topology lacks, which
// [cluster.Described] reports. It passes when the topology has no section for
// linstor, and when the model has no topology.
//
// When no cluster is formed, the error wraps [model.ErrNoCluster]. When the
// cluster didn't list its members, it wraps [model.ErrMembersUnread] and not
// [model.ErrWontRecover], because a later observation can have the list. If the
// section isn't valid, the error says why.
//
// The model must have the parts of the modules incusos, cluster and linstor.
var Described model.Check = func(c *model.Cluster) error {
	err := onCluster(checkDescribed)(c)
	if errors.Is(err, model.ErrMembersUnread) {
		return err
	}

	return model.WontRecover(err)
}

func checkDescribed(c *model.Cluster, s *State) error {
	settings, err := settingsOf(c.Topology)

	switch {
	case err != nil:
		return err
	case settings == nil || s.Unread != "":
		return nil
	case s.Controller.Connection == "":
		return errNotSetUp
	}

	members := slices.Sorted(maps.Keys(c.Members))

	err = unlisted(c, s, members)
	if err != nil {
		return err
	}

	errs := []error{incusPoolDescribed(c, settings), placeCountDescribed(s, settings)}

	for _, member := range members {
		if hasNode(c.Topology, member) {
			errs = append(errs, storageDescribed(c, s, settings, member))
		}
	}

	return report(errs)
}

// incusPoolDescribed holds when Incus has the section's pool on LINSTOR, and when its pools weren't read.
func incusPoolDescribed(c *model.Cluster, settings *Settings) error {
	local := cluster.From(c)
	has, there := local.Drivers[settings.Pool]

	switch {
	case local.PoolsUnread != "" || has.Name == driver:
		return nil
	case there:
		return fmt.Errorf("the Incus pool %s has the driver %s, and the topology has it on LINSTOR", settings.Pool, has.Name)
	case settings.CreatedBy == CreatedByCode:
		return fmt.Errorf("Incus has no pool %s, which the topology leaves to the code of this repository. Apply that code", settings.Pool)
	}

	return fmt.Errorf("Incus has no pool %s. Run virga linstor setup", settings.Pool)
}

// placeCountDescribed holds when the resource group of the section's pool has its place count, and when the model has none of the group.
func placeCountDescribed(s *State, settings *Settings) error {
	count, known := s.PlaceCounts[s.ResourceGroups[settings.Pool]]
	if !known || count == settings.PlaceCount {
		return nil
	}

	return fmt.Errorf("the pool %s has the place count %d in LINSTOR, and the topology gives it %d", settings.Pool, count, settings.PlaceCount)
}

// storageDescribed holds when LINSTOR has the storage on member that the section gives it.
func storageDescribed(c *model.Cluster, s *State, settings *Settings, member string) error {
	satellite := s.Satellites[member]
	pools := satellite.StoragePools

	switch {
	case settings.isDiskless(member) && len(pools) == 0:
		return nil
	case settings.isDiskless(member):
		return fmt.Errorf("the topology lists %s in diskless, and LINSTOR has storage there, %s", member, cluster.Enumerated(pools))
	case len(pools) == 0:
		return fmt.Errorf("LINSTOR has no storage pool on %s, and the topology doesn't list %s in diskless. Run virga linstor setup, or add %s to diskless", member, member, member)
	case !hasPool(pools, settings.StoragePool):
		return fmt.Errorf("LINSTOR has no storage pool %s on %s, which the topology gives it. It has %s there", settings.StoragePool, member, cluster.Enumerated(pools))
	}

	var errs []error

	want := storageOf(c, settings, member)[0]

	for name, under := range satellite.OSPools {
		if strings.EqualFold(name, settings.StoragePool) && under != want.Name {
			errs = append(errs, fmt.Errorf("LINSTOR's storage pool %s on %s is on the IncusOS pool %s, and the topology puts it on %s", name, member, under, want.Name))
			want.Name = under
		}
	}

	return report(append(errs, cluster.CheckStorage(c, member, want)))
}
