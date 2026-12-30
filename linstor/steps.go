package linstor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	golinstor "github.com/LINBIT/golinstor/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

// reconnectTime is how long a gate rides out what one observation can miss on a cluster that is well, as a satellite that connects anew.
const reconnectTime = 10 * time.Second

// The deadlines of the waits for the controller and for a satellite it was told of.
const (
	controllerDeadline = 5 * time.Minute
	satelliteDeadline  = 2 * time.Minute
)

const (
	// osVolume is the volume for LINSTOR in the IncusOS pool, and osUse what IncusOS calls that use.
	osVolume = "linstor"
	osUse    = "linstor"

	// datasetProperty is the property of a storage pool with the ZFS dataset it is on.
	datasetProperty = "StorDriver/StorPoolName"
)

// A node's LINSTOR service and the application that brings its satellite, in its IncusOS API.
const (
	servicePath     = "/1.0/services/linstor"
	applicationPath = "/1.0/applications/" + application

	// pinKey is the key of the application's config that pins it.
	pinKey = "pin_current_versions"
)

// A satellite as LINSTOR's REST API has it.
const (
	satelliteType       = "SATELLITE"
	satelliteInterface  = "default"
	satellitePort       = 3366
	satelliteEncryption = "PLAIN"
)

// The config keys of an Incus pool on LINSTOR. Each member has its own source.
const (
	sourceKey      = "source"
	storagePoolKey = "linstor.resource_group.storage_pool"
	placeCountKey  = "linstor.resource_group.place_count"
)

// onResume ends what a step or a wait says about a controller that is missing.
const onResume = "resume the operation"

// storageEntries adds the gates and the steps of node's IncusOS pool for LINSTOR, wiping the drives of node that wipe names as <node>:<drive>. A diskless node has none.
func storageEntries(p *plan.Plan, c *model.Cluster, s *Settings, node string, wipe []string) {
	pools := storageOf(c, s, node)

	incusos.StorageGates(p, c, node, pools)
	incusos.StorageSteps(p, c, node, pools, wipedOn(node, wipe))
}

// storageOf is node's IncusOS pool for LINSTOR, none on a diskless node.
func storageOf(c *model.Cluster, s *Settings, node string) []incusos.PoolSpec {
	if s.isDiskless(node) {
		return nil
	}

	// The IncusOS pool comes from drives and a layout as one of the cluster module's does.
	local := cluster.Settings{Pools: []cluster.PoolSettings{{Name: s.OSPool, Drives: s.Drives, Layout: s.Layout}}}

	pools := local.PoolSpecs(c.Topology, incusos.From(c).Virtual, node)
	pools[0].Volume, pools[0].Use = osVolume, osUse

	return pools
}

// wipedOn are the drives of node that wipe names as <node>:<drive>.
func wipedOn(node string, wipe []string) []string {
	var drives []string

	for _, value := range wipe {
		drive, ok := strings.CutPrefix(value, node+":")
		if ok {
			drives = append(drives, drive)
		}
	}

	return drives
}

// satelliteEntries adds what makes node a satellite the controller places volumes on: its registration, the wait for it to be online and, unless it is diskless, its storage pool.
func satelliteEntries(p *plan.Plan, c *model.Cluster, s *Settings, node string) {
	p.Step(registerStep(c, node))

	// Before ONLINE the controller refuses any storage pool, as one of a provider the satellite doesn't support.
	p.Wait(plan.Wait{Name: node + "'s satellite is online", Check: SatelliteOnline(node), Deadline: satelliteDeadline, OnFailure: journalOf(node)})

	if !s.isDiskless(node) {
		p.Step(storagePoolStep(c, node, s))
	}
}

// journalOf says where to look when node's satellite stayed OFFLINE, since its service being switched on doesn't say that it runs.
func journalOf(node string) func(report error) string {
	return func(report error) string {
		if !errors.Is(report, errOffline) {
			return ""
		}

		return fmt.Sprintf("The satellite may not run. GET /1.0/debug/log?unit=linstor-satellite on %s's IncusOS API has its journal", node)
	}
}

// enableStep switches node's LINSTOR service on.
func enableStep(c *model.Cluster, node string) plan.Step {
	return plan.Step{
		Name: fmt.Sprintf("enable %s's satellite", node),
		Say:  fmt.Sprintf("switch on %s's LINSTOR service, with PUT %s on its IncusOS API", node, servicePath),
		Do:   switchOn(c, node, servicePath, "enabled"),
		Done: enabled(node),
	}
}

// pinStep pins node's application, so no check for updates takes its satellite off the controller's version.
func pinStep(c *model.Cluster, node string) plan.Step {
	return plan.Step{
		Name: fmt.Sprintf("pin %s's %s", node, application),
		Say:  fmt.Sprintf("pin %s's application %s, so its satellite stays at the controller's version, with PUT %s on its IncusOS API", node, application, applicationPath),
		Do:   switchOn(c, node, applicationPath, pinKey),
		Done: isPinned(node),
	}
}

// switchOn sets key in the config that node's IncusOS API has at path, and sends nothing when it is set already.
func switchOn(c *model.Cluster, node, path, key string) func(ctx context.Context, a *plan.Action) error {
	return func(ctx context.Context, a *plan.Action) error {
		client, err := incusos.NodeClient(a.To(c, node), c, node)
		if err != nil {
			return plan.Final(err)
		}

		config, err := configAt(ctx, client, path)
		if err != nil {
			return err
		}

		// IncusOS answers any PUT to the LINSTOR service by taking a running satellite's DRBD devices down.
		on, ok := config[key].(bool)
		if ok && on {
			return nil
		}

		config[key] = true

		return putConfig(ctx, client, path, config)
	}
}

// configAt is the config that the IncusOS API of client's node has at path, a map, so putConfig gives back every field the node has.
func configAt(ctx context.Context, client *incusos.Client, path string) (map[string]any, error) {
	var current struct {
		Config map[string]any `json:"config"`
	}

	err := client.Get(ctx, path, &current)
	if err != nil {
		return nil, err
	}

	if current.Config == nil {
		current.Config = map[string]any{}
	}

	return current.Config, nil
}

// putConfig replaces the config that the IncusOS API of client's node has at path.
func putConfig(ctx context.Context, client *incusos.Client, path string, config map[string]any) error {
	return client.Do(ctx, http.MethodPut, path, map[string]any{"config": config}, nil)
}

// isPinned holds when node's application is pinned.
func isPinned(node string) model.Check {
	return func(c *model.Cluster) error {
		_, err := staged(From(c), node)
		if err != nil {
			return err
		}

		if !From(c).Nodes[node].Pinned {
			return fmt.Errorf("%s's %s isn't pinned", node, application)
		}

		return nil
	}
}

// enabled holds when node's LINSTOR service is switched on, whether or not its satellite runs yet.
func enabled(node string) model.Check {
	return func(c *model.Cluster) error {
		m := From(c).Nodes[node]

		switch {
		case m.Enabled:
			return nil
		case m.Unread != "":
			return fmt.Errorf("%s's LINSTOR service wasn't read: %s", node, m.Unread)
		}

		return fmt.Errorf("%s's LINSTOR service is switched off", node)
	}
}

// registerStep registers node in LINSTOR as a satellite at the first of the node's own IP addresses.
func registerStep(c *model.Cluster, node string) plan.Step {
	return plan.Step{
		Name: fmt.Sprintf("register %s in LINSTOR", node),
		Say:  fmt.Sprintf("register %s in LINSTOR as a satellite at %s, with POST /v1/nodes on its controller", node, hostOf(c.Nodes[node].Address)),
		Do: func(ctx context.Context, a *plan.Action) error {
			client, err := controllerOf(ctx, a, c, From(c).Nodes[node].Staged)
			if err != nil {
				return err
			}

			addresses, err := addressesOf(From(newest(a, c)), node)
			if err != nil {
				return plan.Final(err)
			}

			nodes, err := client.Nodes.GetAll(ctx)
			if err != nil {
				return answered(err)
			}

			i := slices.IndexFunc(nodes, func(n golinstor.Node) bool { return n.Name == node })
			if i >= 0 {
				return plan.Final(isAt(node, satelliteAddress(nodes[i]), addresses))
			}

			return answered(client.Nodes.Create(ctx, golinstor.Node{
				Name: node,
				Type: satelliteType,
				NetInterfaces: []golinstor.NetInterface{{
					Name: satelliteInterface, Address: net.ParseIP(addresses[0]), SatellitePort: satellitePort, SatelliteEncryptionType: satelliteEncryption,
				}},
			}))
		},
		Done: registered(node),
	}
}

// registered holds when LINSTOR lists node at one of the node's own IP addresses.
func registered(node string) model.Check {
	return func(c *model.Cluster) error {
		s := From(c)

		satellite, err := satelliteOf(s, node)
		if err != nil {
			return err
		}

		addresses, err := addressesOf(s, node)
		if err != nil {
			return err
		}

		return isAt(node, satellite.Address, addresses)
	}
}

// addressesOf are node's own IP addresses, at least one, or why s has none.
func addressesOf(s *State, node string) ([]string, error) {
	m := s.Nodes[node]
	if len(m.Addresses) == 0 {
		return nil, fmt.Errorf("the IP address of %s, which LINSTOR takes a satellite at, isn't known: %s", node, cmp.Or(m.AddressesUnread, "it wasn't looked up"))
	}

	return m.Addresses, nil
}

// isAt refuses a node that LINSTOR lists at none of its addresses.
func isAt(node, listed string, addresses []string) error {
	if slices.Contains(addresses, listed) {
		return nil
	}

	return fmt.Errorf("LINSTOR lists %s at %s, not at %s. If that is a node that is gone, remove it with linstor node lost %s and resume the operation", node, cmp.Or(listed, "no address"), strings.Join(addresses, " or "), node)
}

// storagePoolStep creates LINSTOR's storage pool on node's volume for it.
func storagePoolStep(c *model.Cluster, node string, s *Settings) plan.Step {
	dataset := s.OSPool + "/" + osVolume

	return plan.Step{
		Name: "create LINSTOR's storage pool on " + node,
		Say:  fmt.Sprintf("create the storage pool %s, zfsthin on %s's %s, with POST /v1/nodes/%s/storage-pools on LINSTOR's controller", s.StoragePool, node, dataset, node),
		Do: func(ctx context.Context, a *plan.Action) error {
			client, err := controllerOf(ctx, a, c, From(c).Nodes[node].Staged)
			if err != nil {
				return err
			}

			pools, err := client.Nodes.GetStoragePoolView(ctx)
			if err != nil {
				return answered(err)
			}

			if hasPool(storagePools(node, pools), s.StoragePool) {
				return nil
			}

			return answered(client.Nodes.CreateStoragePool(ctx, node, golinstor.StoragePool{
				StoragePoolName: s.StoragePool,
				ProviderKind:    golinstor.ZFS_THIN,
				Props:           map[string]string{datasetProperty: dataset},
			}))
		},
		Done: func(c *model.Cluster) error {
			satellite, err := satelliteOf(From(c), node)
			if err != nil {
				return err
			}

			if !hasPool(satellite.StoragePools, s.StoragePool) {
				return fmt.Errorf("LINSTOR has no storage pool %s on %s", s.StoragePool, node)
			}

			return nil
		},
	}
}

// hasPool reports whether names has the storage pool name, which LINSTOR compares without case.
func hasPool(names []string, name string) bool {
	return slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, name) })
}

// incusPool is the Incus pool on LINSTOR as the request that creates it for the cluster has it.
func incusPool(s *Settings) api.StoragePoolsPost {
	config := api.ConfigMap{storagePoolKey: s.StoragePool, placeCountKey: strconv.Itoa(s.PlaceCount)}

	return api.StoragePoolsPost{Name: s.Pool, Driver: driver, StoragePoolPut: api.StoragePoolPut{Config: config}}
}

// incusPoolStep creates the Incus pool on LINSTOR on founder.
func incusPoolStep(c *model.Cluster, founder string, s *Settings) plan.Step {
	return plan.Step{
		Name: "create the Incus pool " + s.Pool,
		Say:  fmt.Sprintf("create the Incus pool %s on LINSTOR's storage pool %s with %d replicas of a volume, first on %s, with POST /1.0/storage-pools", s.Pool, s.StoragePool, s.PlaceCount, founder),
		Do: func(ctx context.Context, a *plan.Action) error {
			return cluster.CreatePool(ctx, a.Target, c, founder, incusPool(s), nil)
		},
		Done: cluster.PoolCreated(s.Pool, founder),
	}
}

// definePoolStep defines the Incus pool on LINSTOR on member with its source, which a member that is defined without one never gets.
func definePoolStep(c *model.Cluster, member string, s *Settings) plan.Step {
	return plan.Step{
		Name: fmt.Sprintf("define the Incus pool %s on %s", s.Pool, member),
		Say:  fmt.Sprintf("define the Incus pool %s on %s with the source %s, its resource group in LINSTOR, with POST /1.0/storage-pools?target=%s", s.Pool, member, s.Pool, member),
		Do: func(ctx context.Context, a *plan.Action) error {
			post := api.StoragePoolsPost{Name: s.Pool, Driver: driver, StoragePoolPut: api.StoragePoolPut{Config: api.ConfigMap{sourceKey: s.Pool}}}

			return cluster.DefinePool(ctx, a.Target, c, member, post)
		},
		Done: poolDefined(s.Pool, member),
	}
}

// poolDefined holds when member has the Incus pool named pool, whether or not the pool is created there.
func poolDefined(pool, member string) model.Check {
	return func(c *model.Cluster) error {
		err := poolsRead(c)
		if err != nil {
			return err
		}

		p := cluster.From(c).Pools[pool][member]

		switch {
		case p.Unread != "":
			return fmt.Errorf("the Incus pool %s wasn't read on %s: %s", pool, member, p.Unread)
		case p.Status == "" || p.Status == api.StoragePoolStatusUnknown:
			return fmt.Errorf("the Incus pool %s isn't defined on %s", pool, member)
		}

		return nil
	}
}

// createPoolStep creates the Incus pool on LINSTOR, which every member has defined, for the cluster through member.
func createPoolStep(c *model.Cluster, member string, s *Settings) plan.Step {
	return plan.Step{
		Name: "create the Incus pool " + s.Pool,
		Say:  fmt.Sprintf("create the Incus pool %s on LINSTOR's storage pool %s with %d replicas of a volume, with POST /1.0/storage-pools", s.Pool, s.StoragePool, s.PlaceCount),
		Do: func(ctx context.Context, a *plan.Action) error {
			return cluster.CreatePool(ctx, a.Target, c, member, incusPool(s), nil)
		},
		Done: poolCreated(s.Pool),
	}
}

// poolCreated holds when Incus has the pool named pool as Created for the cluster.
func poolCreated(pool string) model.Check {
	return func(c *model.Cluster) error {
		err := poolsRead(c)
		if err != nil {
			return err
		}

		status, listed := cluster.From(c).PoolStatuses[pool]

		switch {
		case !listed:
			return fmt.Errorf("Incus lists no pool %s", pool)
		case status != api.StoragePoolStatusCreated:
			return fmt.Errorf("the Incus pool %s is %s for the cluster, not %s", pool, status, api.StoragePoolStatusCreated)
		}

		return nil
	}
}

// poolsRead holds when Incus's pools were read.
func poolsRead(c *model.Cluster) error {
	unread := cluster.From(c).PoolsUnread
	if unread != "" {
		return fmt.Errorf("the cluster's pools weren't read: %s", unread)
	}

	return nil
}

// clearExactSize clears the exact size on definitions, so the devices of their volumes keep the size they have.
func clearExactSize(ctx context.Context, a *plan.Action, c *model.Cluster, definitions []string) error {
	client, err := controllerOf(ctx, a, c, From(c).Controller.Version)
	if err != nil {
		return err
	}

	for _, definition := range definitions {
		err := client.ResourceDefinitions.Modify(ctx, definition, golinstor.GenericPropsModify{DeleteProps: golinstor.DeleteProps{exactProperty}})
		if err != nil && !errors.Is(err, golinstor.NotFoundError) { // a volume that is gone has no device to shrink
			return answered(err)
		}
	}

	return nil
}

// newest is the newest model a's run has, and the plan's model c while it has none.
func newest(a *plan.Action, c *model.Cluster) *model.Cluster {
	return cmp.Or(a.Target.Earlier, c)
}

// controllerOf is a client for the controller the newest model has the cluster's Incus use. version is what the error asks for when it uses none.
func controllerOf(ctx context.Context, a *plan.Action, c *model.Cluster, version string) (*controllerClient, error) {
	live := newest(a, c)
	if connectionOf(live) == "" {
		return nil, plan.Final(unset(version, onResume))
	}

	return newControllerClient(ctx, a.Target, live)
}

// answered marks err final when the controller answered it. Any other error got no answer.
func answered(err error) error {
	_, refused := errors.AsType[golinstor.ApiCallError](err)
	if refused || errors.Is(err, golinstor.NotFoundError) {
		return plan.Final(err)
	}

	return err
}
