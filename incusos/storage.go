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

// IncusVolume is the volume a pool gets for Incus.
const IncusVolume = "incus"

// incusUse is the use of a volume for Incus.
const incusUse = "incus"

// driveIDs is the directory of drives by the id hardware gives them.
const driveIDs = "/dev/disk/by-id/"

// importPool is how a drive's old pool is imported with its key, as the plan's messages give it.
const importPool = "Import it with its key, POST /1.0/system/storage/:import-pool"

// wipeTimeout bounds the request that wipes a drive, which IncusOS stops with the request.
var wipeTimeout = 5 * time.Minute

// PoolSpec is a local pool of one node: an IncusOS pool on drives, with a volume for one application.
type PoolSpec struct {
	Name   string
	Type   string // an IncusOS pool type, "zfs-raid0"
	Drives []DriveSpec
	Volume string // the volume's name, IncusVolume when ""
	Use    string // the application the volume is for, as IncusOS names it, "incus" when ""
}

// DriveSpec is a drive by the topology's name and by its id on the node.
type DriveSpec struct {
	Name string
	ID   string // "/dev/disk/by-id/..."
}

// ids are the ids of the pool's drives.
func (p PoolSpec) ids() []string {
	ids := make([]string, len(p.Drives))
	for i, d := range p.Drives {
		ids[i] = d.ID
	}

	return ids
}

// DriveID is where a drive of the topology is on a node: by the id hardware gives it, or on a virtual node by its device's name.
func DriveID(virtual bool, d topology.Drive) string {
	if virtual {
		return topology.VirtualDriveID(d)
	}

	return driveIDs + d.ID
}

// StorageGates adds the drive rule for every drive of pools on node, and a note for a kept drive that looks free.
func StorageGates(p *plan.Plan, c *model.Cluster, node string, pools []PoolSpec) {
	kept := From(c).Kept

	for _, pool := range pools {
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

// StorageSteps adds, for each pool: a wipe of each of its drives that wipe names, which it cautions of, the pool and its volume.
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

		p.Step(poolStep(c, node, pool))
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
		Done: func(c *model.Cluster) error {
			_, err := poolOf(c, node, pool.Name)

			return err
		},
	}
}

// volumeStep creates the volume in node's pool.
func volumeStep(c *model.Cluster, node string, pool PoolSpec) plan.Step {
	name, use := cmp.Or(pool.Volume, IncusVolume), cmp.Or(pool.Use, incusUse)

	return plan.Step{
		Name: fmt.Sprintf("create volume %s/%s on %s", pool.Name, name, node),
		Say:  fmt.Sprintf("create the volume %s for the use %s in %s's pool %s, with POST /1.0/system/storage/:create-volume", name, use, node, pool.Name),
		Do: func(ctx context.Context, a *plan.Action) error {
			client, err := clientOf(a, c, node)
			if err != nil {
				return err
			}

			return client.Do(ctx, http.MethodPost, "/1.0/system/storage/:create-volume", volume{Pool: pool.Name, Name: name, Use: use}, nil)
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

// volume is the body of POST /1.0/system/storage/:create-volume.
type volume struct {
	Pool string `json:"pool"`
	Name string `json:"name"`
	Use  string `json:"use"` // the application the volume is for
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
