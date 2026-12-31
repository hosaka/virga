package incusos

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	osapi "github.com/lxc/incus-os/incus-osd/api"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/topology"
)

// IncusVolume is the name of the volume that a pool gets for Incus when its
// [PoolSpec] names no other volume.
const IncusVolume = "incus"

// incusUse is the use of a volume for Incus.
const incusUse = "incus"

// driveIDs is the directory of drives by the id hardware gives them.
const driveIDs = "/dev/disk/by-id/"

// importPool is how a drive's old pool is imported with its key, as the plan's messages give it.
const importPool = "Import it with its key, POST /1.0/system/storage/:import-pool"

// wipeTimeout bounds the request that wipes a drive, which IncusOS stops with the request.
var wipeTimeout = 5 * time.Minute

// PoolSpec describes one volume for one application to create on one node, in
// an IncusOS pool. With Drives, the pool is a local storage pool that Virga
// creates on drives of the node. Without Drives, the pool is one that the node
// has already. [StorageGates] and [StorageSteps] take a list of them.
type PoolSpec struct {
	// Name is the name of the IncusOS pool.
	Name string

	// Type is the type of the IncusOS pool, such as "zfs-raid0". It doesn't
	// count without Drives.
	Type string

	// Drives are the drives that the pool is made of. If there are none,
	// the node has the pool already.
	Drives []DriveSpec

	// Volume is the name of the volume to create in the pool. If it is "",
	// the name is IncusVolume.
	Volume string

	// Use is the application that the volume is for, as IncusOS names it.
	// If it is "", the use is "incus".
	Use string

	// Quota is the quota of the volume in bytes. If it is 0, the volume has
	// no quota.
	Quota int64
}

// DriveSpec names one drive of a node in two ways: as the topology names it and
// as the node has it. The topology is the description of the cluster.
type DriveSpec struct {
	// Name is the name of the drive in the topology.
	Name string

	// ID is the path of the drive on the node, such as
	// "/dev/disk/by-id/nvme-Samsung_SSD_990". DriveID returns it for a
	// drive of the topology.
	ID string
}

// ids are the ids of the pool's drives.
func (p PoolSpec) ids() []string {
	ids := make([]string, len(p.Drives))
	for i, d := range p.Drives {
		ids[i] = d.ID
	}

	return ids
}

// DriveID returns the path at which a node has the drive d of the topology. For
// a real node, the path is "/dev/disk/by-id/" and the ID of d. Give true for
// virtual when the node is a virtual machine of an environment. The path then
// has the Name of d in it, and the ID of d doesn't count.
func DriveID(virtual bool, d topology.Drive) string {
	if virtual {
		return topology.VirtualDriveID(d)
	}

	return driveIDs + d.ID
}

// StorageGates adds to the plan p the gates that pools need on node. Call it
// with the same pools as [StorageSteps]. c is the model that the plan is built
// from.
//
// For a pool without drives, it adds a gate with the name "pool <node>:<pool>".
// The gate refuses the plan when node wasn't read and when node has no such
// pool. It adds this gate one time for each name, also when more than one of
// pools has the name.
//
// It adds one gate for each drive, with the name "drive <node>:<drive>". The
// gate refuses the plan when node wasn't read, when node has no such drive,
// when node boots from the drive, and when the drive is in a pool of another
// name.
//
// It also adds a note for each drive that is in no pool now although Virga
// created a pool on it before. The document that this module keeps about the
// cluster says so. This happens after a reinstall of the node, which can't open
// the old pool. The note says how to import the pool or how to have Virga wipe
// the drive.
func StorageGates(p *plan.Plan, c *model.Cluster, node string, pools []PoolSpec) {
	kept := From(c).Kept
	present := map[string]bool{}

	for _, pool := range pools {
		if len(pool.Drives) == 0 && !present[pool.Name] {
			present[pool.Name] = true

			p.Gate(fmt.Sprintf("pool %s:%s", node, pool.Name), hasPool(node, pool.Name))
		}

		for _, d := range pool.Drives {
			p.Gate(fmt.Sprintf("drive %s:%s", node, d.Name), driveRule(node, pool.Name, d))

			before := kept.pool(node, d.Name)
			if before != "" && looksFree(c, node, d.ID) {
				p.Note(fmt.Sprintf("%s's drive %s looks free, but Virga created pool %s on it before. A reinstalled node can't open that pool. %s, or pass --wipe %s:%s",
					node, d.Name, before, importPool, node, d.Name))
			}
		}
	}
}

// StorageSteps adds to the plan p the steps that create pools on node. For each
// pool with drives it adds a step that creates the IncusOS pool and a step that
// creates the volume in it. For a pool without drives it adds only the step
// that creates the volume. Each step is done when the model shows its result on
// node, so Virga doesn't create a pool or a volume that is there already. c is
// the model that the plan is built from.
//
// The step that creates a volume gives it the quota of its [PoolSpec]. It
// doesn't change the quota of a volume that is there already.
//
// wipe has the names, in the topology, of the drives that Virga can wipe. For
// each drive of a pool that wipe names and that c shows in no pool,
// StorageSteps first adds a step that wipes the drive with everything on it,
// and a caution in the plan that says so.
//
// The step that creates a pool also saves the drives of the pool in the
// document that this module keeps about the cluster, and it tells the user to
// save the recovery key of the pool.
func StorageSteps(p *plan.Plan, c *model.Cluster, node string, pools []PoolSpec, wipe []string) {
	for _, pool := range pools {
		for _, d := range pool.Drives {
			if !slices.Contains(wipe, d.Name) || !looksFree(c, node, d.ID) {
				continue
			}

			step := wipeStep(c, node, pool.Name, d)
			p.Step(step)

			if !p.Finished(step.Name) {
				p.Caution(fmt.Sprintf("wipes the drive %s of %s with everything on it", d.Name, node))
			}
		}

		if len(pool.Drives) > 0 {
			p.Step(poolStep(c, node, pool))
		}

		p.Step(volumeStep(c, node, pool))
	}
}

// driveRule refuses node's drive d for pool when the node lacks it, boots from it or has it in another pool.
func driveRule(node, pool string, d DriveSpec) model.Check {
	return func(c *model.Cluster) error {
		n, err := readOf(c, node)
		if err != nil {
			return err
		}

		drive, ok := n.drive(d.ID)

		switch {
		case !ok:
			return fmt.Errorf("%s has no drive %s", node, d.ID)
		case drive.Boot:
			return fmt.Errorf("%s's drive %s boots the node, and a boot drive is never wiped. Take it out of pool %s", node, d.Name, pool)
		case drive.MemberPool != "" && drive.MemberPool != pool:
			return fmt.Errorf("%s's drive %s belongs to pool %s. Delete that pool on the node, or take the drive out of pool %s", node, d.Name, drive.MemberPool, pool)
		}

		return nil
	}
}

// hasPool refuses node when it lacks the IncusOS pool named pool.
func hasPool(node, pool string) model.Check {
	return func(c *model.Cluster) error {
		_, err := poolOf(c, node, pool)

		return err
	}
}

// wipeStep wipes node's drive d, unless the node has it in pool already.
func wipeStep(c *model.Cluster, node, pool string, d DriveSpec) plan.Step {
	return plan.Step{
		Name: fmt.Sprintf("wipe %s:%s", node, d.Name),
		Say:  fmt.Sprintf("wipe %s's drive %s, %s, with POST /1.0/system/storage/:wipe-drive", node, d.Name, d.ID),
		Do: func(ctx context.Context, a *plan.Action) error {
			client, storage, err := readStorage(ctx, a, c, node)
			if err != nil {
				return err
			}

			// A resume may name a drive that an earlier run put in its pool, and IncusOS refuses to wipe it.
			if memberPool(storage, d.ID) == pool {
				a.Say(fmt.Sprintf("%s's drive %s is in pool %s already, not wiped", node, d.Name, pool))

				return nil
			}

			return client.Within(wipeTimeout).Do(ctx, http.MethodPost, "/1.0/system/storage/:wipe-drive", osapi.SystemStorageWipe{ID: d.ID}, nil)
		},
	}
}

// poolStep creates node's IncusOS pool and keeps its drives.
func poolStep(c *model.Cluster, node string, pool PoolSpec) plan.Step {
	ids := pool.ids()

	return plan.Step{
		Name: fmt.Sprintf("create pool %s on %s", pool.Name, node),
		Say:  fmt.Sprintf("create %s's IncusOS pool %s, %s on %s, with PUT /1.0/system/storage", node, pool.Name, pool.Type, strings.Join(ids, " ")),
		Do: func(ctx context.Context, a *plan.Action) error {
			client, storage, err := readStorage(ctx, a, c, node)
			if err != nil {
				return err
			}

			config, err := withPools(storage.Config, []osapi.SystemStoragePool{{Name: pool.Name, Type: pool.Type, Devices: ids}})
			if err != nil {
				return err
			}

			err = client.Do(ctx, http.MethodPut, "/1.0/system/storage", storageWrite{Config: config}, nil)
			if plan.IsFinal(err) {
				return fmt.Errorf("%w. A drive may hold a pool from before a reinstall, which the node can't open. %s, or resume with %s", err, importPool, wipeFlags(node, pool))
			}

			if err != nil {
				return err
			}

			a.Say(fmt.Sprintf("save the recovery key of pool %s on %s, GET /1.0/system/security shows it under pool_recovery_keys", pool.Name, node))

			return a.Keep(moduleName, keptNow(a, c).with(node, pool))
		},
		Done: hasPool(node, pool.Name),
	}
}

// volumeStep creates the volume in node's pool.
func volumeStep(c *model.Cluster, node string, pool PoolSpec) plan.Step {
	name, use := cmp.Or(pool.Volume, IncusVolume), cmp.Or(pool.Use, incusUse)

	quota := ""
	if pool.Quota != 0 {
		quota = "with a quota of " + ByteSize(pool.Quota) + ", "
	}

	return plan.Step{
		Name: fmt.Sprintf("create volume %s/%s on %s", pool.Name, name, node),
		Say:  fmt.Sprintf("create the volume %s for the use %s in %s's pool %s, %swith POST /1.0/system/storage/:create-volume", name, use, node, pool.Name, quota),
		Do: func(ctx context.Context, a *plan.Action) error {
			client, err := clientOf(a, c, node)
			if err != nil {
				return err
			}

			return client.Do(ctx, http.MethodPost, "/1.0/system/storage/:create-volume", volume{Pool: pool.Name, Name: name, Use: use, Quota: pool.Quota}, nil)
		},
		Done: func(c *model.Cluster) error {
			p, err := poolOf(c, node, pool.Name)
			if err != nil {
				return err
			}

			if !slices.Contains(p.Volumes, name) {
				return fmt.Errorf("%s's pool %s has no volume %s", node, pool.Name, name)
			}

			return nil
		},
	}
}

// ByteSize returns n bytes as a size in the largest binary unit that divides n
// with nothing left over, such as "20GiB" or "1536MiB". For zero it returns
// "0B".
func ByteSize(n int64) string {
	units := []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}

	i := 0
	for n != 0 && n%1024 == 0 && i < len(units)-1 {
		n /= 1024
		i++
	}

	return fmt.Sprintf("%d%s", n, units[i])
}

// volume is the body of POST /1.0/system/storage/:create-volume.
type volume struct {
	Pool  string `json:"pool"`
	Name  string `json:"name"`
	Use   string `json:"use"`             // the application the volume is for
	Quota int64  `json:"quota,omitempty"` // in bytes
}

// storageRead is what GET /1.0/system/storage says, with the config as the node gave it.
type storageRead struct {
	Config json.RawMessage          `json:"config"`
	State  osapi.SystemStorageState `json:"state"`
}

// storageWrite is the body of PUT /1.0/system/storage.
type storageWrite struct {
	Config json.RawMessage `json:"config"`
}

// withPools is config with pools in place of its own, and every other field as it is.
func withPools(config json.RawMessage, pools []osapi.SystemStoragePool) (json.RawMessage, error) {
	var fields map[string]json.RawMessage

	if len(config) > 0 {
		err := json.Unmarshal(config, &fields)
		if err != nil {
			return nil, fmt.Errorf("the storage config: %w", err)
		}
	}

	if fields == nil {
		fields = map[string]json.RawMessage{}
	}

	raw, err := json.Marshal(pools)
	if err != nil {
		return nil, err
	}

	fields["pools"] = raw

	return json.Marshal(fields)
}

// readStorage is a client of node and what its GET /1.0/system/storage says.
func readStorage(ctx context.Context, a *plan.Action, c *model.Cluster, node string) (*Client, storageRead, error) {
	var storage storageRead

	client, err := clientOf(a, c, node)
	if err != nil {
		return nil, storage, err
	}

	err = client.Get(ctx, "/1.0/system/storage", &storage)
	if err != nil {
		return nil, storage, err
	}

	return client, storage, nil
}

// memberPool is the pool storage has the drive id in, "" when none.
func memberPool(storage storageRead, id string) string {
	for _, d := range storage.State.Drives {
		if d.ID == id {
			return d.MemberPool
		}
	}

	return ""
}

// wipeFlags are the --wipe flags of node's drives of pool.
func wipeFlags(node string, pool PoolSpec) string {
	flags := make([]string, len(pool.Drives))
	for i, d := range pool.Drives {
		flags[i] = fmt.Sprintf("--wipe %s:%s", node, d.Name)
	}

	return strings.Join(flags, " ")
}

// readOf is node's part in c, or why c doesn't have it read.
func readOf(c *model.Cluster, node string) (Node, error) {
	n, ok := From(c).Nodes[node]

	switch {
	case !ok:
		return Node{}, fmt.Errorf("%s isn't in the model", node)
	case n.Unread != "":
		return Node{}, unanswered(node, n)
	}

	return n, nil
}

// looksFree reports whether c shows node's drive id in no pool and not booting the node.
func looksFree(c *model.Cluster, node, id string) bool {
	n, err := readOf(c, node)
	if err != nil {
		return false
	}

	d, ok := n.drive(id)

	return ok && !d.Boot && d.MemberPool == ""
}

// poolOf is node's IncusOS pool named pool in c.
func poolOf(c *model.Cluster, node, pool string) (Pool, error) {
	n, err := readOf(c, node)
	if err != nil {
		return Pool{}, err
	}

	i := slices.IndexFunc(n.Pools, func(p Pool) bool { return p.Name == pool })
	if i < 0 {
		return Pool{}, fmt.Errorf("%s has no pool %s", node, pool)
	}

	return n.Pools[i], nil
}

// drive is the node's drive of id.
func (n Node) drive(id string) (Drive, bool) {
	i := slices.IndexFunc(n.Drives, func(d Drive) bool { return d.ID == id })
	if i < 0 {
		return Drive{}, false
	}

	return n.Drives[i], true
}

// keptNow is what the module kept as the newest model shows it: the target's Earlier, which an observation FromEarlier leaves, or before any the plan's model c.
func keptNow(a *plan.Action, c *model.Cluster) Kept {
	if a.Target.Earlier != nil && a.Target.Earlier.HasPart(moduleName) {
		return From(a.Target.Earlier).Kept
	}

	return From(c).Kept
}

// pool is the pool k has on node's drive, "" when none.
func (k Kept) pool(node, drive string) string {
	for _, p := range k.Pools {
		if p.Node == node && p.Drive == drive {
			return p.Pool
		}
	}

	return ""
}

// with is k with node's drives of pool in pool, in place of what k had for those drives.
func (k Kept) with(node string, pool PoolSpec) Kept {
	pools := slices.DeleteFunc(slices.Clone(k.Pools), func(p KeptPool) bool {
		return p.Node == node && slices.ContainsFunc(pool.Drives, func(d DriveSpec) bool { return d.Name == p.Drive })
	})

	for _, d := range pool.Drives {
		pools = append(pools, KeptPool{Node: node, Drive: d.Name, Pool: pool.Name})
	}

	return Kept{Pools: pools}
}
