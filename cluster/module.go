// Package cluster is the module that owns the cluster as Incus sees it: its members, its instances and its storage pools.
package cluster

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"
	"sync"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// Module is the cluster module.
type Module struct{}

var (
	_ module.Module        = Module{}
	_ module.Diagnoser     = Module{}
	_ module.StatusColumns = Module{}
)

// Name is the key of its part in the model.
func (Module) Name() string {
	return moduleName
}

// Reads is nil: cluster reads only the core.
func (Module) Reads() []string {
	return nil
}

// Observe reads every node and, once the cluster is formed, its instances and pools, all in parallel and each within RequestTimeout.
func (Module) Observe(ctx context.Context, t *module.Target, c *model.Cluster, _ json.RawMessage) (any, error) {
	s := &State{Nodes: map[string]Node{}, Instances: []Instance{}, Pools: map[string]map[string]Pool{}}

	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)

	for name, node := range c.Nodes {
		wg.Go(func() {
			n := observeNode(ctx, t, node.Address)

			mu.Lock()
			defer mu.Unlock()

			s.Nodes[name] = n
		})
	}

	if c.Server != nil {
		wg.Go(func() {
			instances, pools, unread := observeLists(ctx, t, c)

			mu.Lock()
			defer mu.Unlock()

			s.Instances, s.Pools, s.Unread = instances, pools, unread
		})
	}

	wg.Wait()

	// A cancelled observation is no model, rather than one where nothing answered.
	err := ctx.Err()
	if err != nil {
		return nil, err
	}

	return s, nil
}

// DecodePart reads the part from a recorded model, refusing a field it doesn't know.
func (Module) DecodePart(data []byte) (any, error) {
	var s State

	err := model.UnmarshalStrict(data, &s)
	if err != nil {
		return nil, err
	}

	return &s, nil
}

// Checks are what virga status evaluates.
func (Module) Checks() []model.NamedCheck {
	return []model.NamedCheck{{Name: "cluster.healthy", Check: Healthy}}
}

// StatusColumns are whether something answers at each node's address and whether its Incus says it's clustered.
func (Module) StatusColumns() []module.Column {
	return []module.Column{
		{Header: "ANSWERS", Value: answers},
		{Header: "CLUSTERED", Value: clustered},
	}
}

func answers(c *model.Cluster, node string) string {
	return yesNo(From(c).Nodes[node].Answers)
}

// clustered is "-" for a node whose Incus wasn't read.
func clustered(c *model.Cluster, node string) string {
	n, ok := From(c).Nodes[node]
	if !ok || n.Unread != "" {
		return "-"
	}

	return yesNo(n.Clustered)
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}

	return "no"
}

// Diagnose asks the node's own Incus API whether it's clustered, the members it sees, its roles and the status of each pool on it.
func (Module) Diagnose(ctx context.Context, t *module.Target, c *model.Cluster, node string) module.Diagnosis {
	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	srv, err := t.Incus(ctx, "https://"+c.Nodes[node].Address)
	if err != nil {
		return module.Diagnosis{Lines: []string{"its Incus doesn't answer: " + reason(ctx, err)}}
	}

	if !srv.IsClustered() {
		return module.Diagnosis{Lines: []string{"its Incus answers and isn't clustered"}, Answered: true}
	}

	lines := append(membership(ctx, srv, node), poolStatuses(ctx, srv, node)...)

	return module.Diagnosis{Lines: lines, Answered: true}
}

// membership is each member's status as the node sees it, by name, and the node's own roles.
func membership(ctx context.Context, srv incus.InstanceServer, node string) []string {
	members, err := srv.GetClusterMembers()
	if err != nil {
		return []string{"its member list: " + reason(ctx, err)}
	}

	slices.SortFunc(members, func(a, b api.ClusterMember) int { return strings.Compare(a.ServerName, b.ServerName) })

	var (
		seen  []string
		roles = "none"
	)

	for _, m := range members {
		seen = append(seen, m.ServerName+" "+m.Status)

		if m.ServerName == node && len(m.Roles) > 0 {
			roles = strings.Join(m.Roles, ", ")
		}
	}

	return []string{"sees " + strings.Join(seen, ", "), "its roles: " + roles}
}

// poolStatuses are each pool's status on the node, as its own Incus API says.
func poolStatuses(ctx context.Context, srv incus.InstanceServer, node string) []string {
	names, err := srv.GetStoragePoolNames()
	if err != nil {
		return []string{"its pools: " + reason(ctx, err)}
	}

	var lines []string

	for _, name := range names {
		p := readPool(ctx, srv.UseTarget(node), name)
		lines = append(lines, fmt.Sprintf("pool %s: %s", name, cmp.Or(p.Unread, p.Status)))
	}

	return lines
}

// observeNode probes the node's address, then asks its own GET /1.0, within RequestTimeout.
func observeNode(ctx context.Context, t *module.Target, address string) Node {
	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	conn, err := (&net.Dialer{Timeout: module.DialTimeout}).DialContext(ctx, "tcp", address)
	if err != nil {
		return Node{Unread: reason(ctx, err)}
	}

	_ = conn.Close()

	srv, err := t.Incus(ctx, "https://"+address)
	if err != nil {
		return Node{Answers: true, Unread: reason(ctx, err)}
	}

	return Node{Answers: true, Clustered: srv.IsClustered()}
}

// observeLists reads the instances and each pool's status on each member within RequestTimeout. When a list fails, both are empty and unread says why.
func observeLists(ctx context.Context, t *module.Target, c *model.Cluster) (instances []Instance, pools map[string]map[string]Pool, unread string) {
	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	instances, pools, err := readLists(ctx, t, c)
	if err != nil {
		return []Instance{}, map[string]map[string]Pool{}, reason(ctx, err)
	}

	return instances, pools, ""
}

// readLists reads the instances of every project and the pools, through the cluster's API.
func readLists(ctx context.Context, t *module.Target, c *model.Cluster) ([]Instance, map[string]map[string]Pool, error) {
	srv, err := t.Cluster(ctx, c)
	if err != nil {
		return nil, nil, err
	}

	all, err := srv.GetInstancesAllProjects(api.InstanceTypeAny)
	if err != nil {
		return nil, nil, fmt.Errorf("the instances: %w", err)
	}

	names, err := srv.GetStoragePoolNames()
	if err != nil {
		return nil, nil, fmt.Errorf("the storage pools: %w", err)
	}

	instances := make([]Instance, 0, len(all))
	for _, i := range all {
		instances = append(instances, Instance{
			Project:             i.Project,
			Name:                i.Name,
			Type:                i.Type,
			Member:              i.Location,
			Status:              i.Status,
			Evacuate:            i.ExpandedConfig["cluster.evacuate"],
			StopPriority:        i.ExpandedConfig["boot.stop.priority"],
			AutostartPriority:   i.ExpandedConfig["boot.autostart.priority"],
			HostShutdownTimeout: i.ExpandedConfig["boot.host_shutdown_timeout"],
		})
	}

	return instances, readPools(ctx, srv, names, slices.Sorted(maps.Keys(c.Members))), nil
}

// readPools asks each member for each pool in parallel, so a member that doesn't answer holds up only its own entries.
func readPools(ctx context.Context, srv incus.InstanceServer, names, members []string) map[string]map[string]Pool {
	pools := map[string]map[string]Pool{}
	for _, name := range names {
		pools[name] = map[string]Pool{}
	}

	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)

	for _, name := range names {
		for _, member := range members {
			wg.Go(func() {
				p := readPool(ctx, srv.UseTarget(member), name)

				mu.Lock()
				defer mu.Unlock()

				pools[name][member] = p
			})
		}
	}

	wg.Wait()

	return pools
}

// readPool is a pool's status on the member srv targets.
func readPool(ctx context.Context, srv incus.InstanceServer, name string) Pool {
	pool, _, err := srv.GetStoragePool(name)
	if err != nil {
		return Pool{Unread: reason(ctx, err)}
	}

	return Pool{Status: pool.Status}
}

// reason is why a read failed, on one line, naming the deadline when ctx's passed.
func reason(ctx context.Context, err error) string {
	text := strings.ReplaceAll(err.Error(), "\n", ", ")

	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Sprintf("the read took over %s: %s", module.RequestTimeout, text)
	}

	return text
}
