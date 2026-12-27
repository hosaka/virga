package linstor

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/lxc/incus/v7/shared/api"
	"golang.org/x/sync/errgroup"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// driver is the storage driver of an Incus pool on LINSTOR.
const driver = "linstor"

const (
	// prefixKey is the config key of an Incus pool with what its volumes' names in LINSTOR start with, defaultPrefix when unset.
	prefixKey     = "linstor.volume.prefix"
	defaultPrefix = "incus-volume-"

	// groupKey is the config key of an Incus pool with the name of its resource group in LINSTOR, the pool's own when unset.
	groupKey = "linstor.resource_group.name"
)

// snapshotReads is how many volumes' snapshots are asked for at once.
const snapshotReads = 10

// The types Incus gives a volume.
const (
	containerVolume = "container"
	vmVolume        = "virtual-machine"
	imageVolume     = "image"
	customVolume    = "custom"
)

// linstorTypes are the types of Incus's volumes as LINSTOR has them.
var linstorTypes = map[string]string{
	containerVolume: "containers",
	vmVolume:        "virtual-machines",
	imageVolume:     "images",
	customVolume:    "custom",
}

// observeIncus reads Incus's pools on LINSTOR within RequestTimeout: the volumes and snapshots in them, by the names LINSTOR has for them and in their order, and each pool's resource group, by pool. When a list can't be read there are no names, and unread says why.
func observeIncus(ctx context.Context, t *module.Target, c *model.Cluster) (names []string, groups map[string]string, unread string) {
	groups = map[string]string{}

	local := cluster.From(c)
	if local.PoolsUnread != "" {
		return []string{}, groups, "the pools weren't read: " + local.PoolsUnread
	}

	pools := slices.DeleteFunc(slices.Sorted(maps.Keys(local.Drivers)), func(pool string) bool { return local.Drivers[pool].Name != driver })
	if len(pools) == 0 {
		return []string{}, groups, ""
	}

	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	// Every pool's config before any volume, so a list that fails hides no pool's group.
	configs, err := readConfigs(ctx, t, c, pools)
	for pool, config := range configs {
		groups[pool] = cmp.Or(config[groupKey], pool)
	}

	if err != nil {
		return []string{}, groups, module.WhyUnread(ctx, "the read of Incus's pools", err)
	}

	names = []string{}

	for _, pool := range pools {
		volumes, err := readVolumes(ctx, t, c, pool, cmp.Or(configs[pool][prefixKey], defaultPrefix))
		if err != nil {
			return []string{}, groups, module.WhyUnread(ctx, "the read of Incus's volumes", fmt.Errorf("pool %s: %w", pool, err))
		}

		names = append(names, volumes...)
	}

	slices.Sort(names)

	return names, groups, ""
}

// readConfigs are the configs of pools, by pool, those read before one that fails.
func readConfigs(ctx context.Context, t *module.Target, c *model.Cluster, pools []string) (map[string]api.ConfigMap, error) {
	srv, err := t.Cluster(ctx, c)
	if err != nil {
		return nil, err
	}

	configs := map[string]api.ConfigMap{}

	for _, pool := range pools {
		p, _, err := srv.GetStoragePool(pool)
		if err != nil {
			return configs, fmt.Errorf("pool %s: %w", pool, err)
		}

		configs[pool] = p.Config
	}

	return configs, nil
}

// readVolumes are pool's volumes of every project and their snapshots, which Incus leaves out of its list of volumes, by LINSTOR's names, which start with prefix. It asks for the snapshots of snapshotReads volumes at once, and for no more after one failed.
func readVolumes(ctx context.Context, t *module.Target, c *model.Cluster, pool, prefix string) ([]string, error) {
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(snapshotReads)

	// Within the group's ctx, so a failure ends the reads beside it.
	srv, err := t.Cluster(ctx, c)
	if err != nil {
		return nil, err
	}

	volumes, err := srv.GetStoragePoolVolumesAllProjects(pool)
	if err != nil {
		return nil, fmt.Errorf("the volumes: %w", err)
	}

	snapshots := make([][]string, len(volumes)) // by the volume's place in volumes

	for i, v := range volumes {
		if v.Type == imageVolume {
			continue
		}

		g.Go(func() error {
			err := ctx.Err()
			if err != nil {
				return err
			}

			snapshots[i], err = srv.UseProject(v.Project).GetStoragePoolVolumeSnapshotNames(pool, v.Type, v.Name)
			if err != nil {
				return fmt.Errorf("the snapshots of %s %s: %w", v.Type, v.Name, err)
			}

			return nil
		})
	}

	err = g.Wait()
	if err != nil {
		return nil, err
	}

	var names []string

	for i, v := range volumes {
		name := linstorName(prefix, v)
		names = append(names, name)

		for _, snapshot := range snapshots[i] {
			names = append(names, name+"/"+snapshot)
		}
	}

	return names, nil
}

// linstorName is v by its resource definition's Aux/Incus/type and Aux/Incus/name, in a pool whose volumes start with prefix.
func linstorName(prefix string, v api.StorageVolume) string {
	name := v.Name

	// Incus puts the project before a custom volume in any project, and before an instance outside the default one.
	if v.Type == customVolume || (v.Type != imageVolume && v.Project != api.ProjectDefaultName) {
		name = v.Project + "_" + name
	}

	return linstorTypes[v.Type] + "/" + prefix + name
}
