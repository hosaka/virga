package ovn

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// servicePath is the OVN service in a node's IncusOS API.
const servicePath = "/1.0/services/ovn"

// listTable starts a command that prints a table of a central's southbound database, asked of its own server whether or not that leads.
var listTable = []string{"ovn-sbctl", "--db=unix:/run/ovn/ovnsb_db.sock", "--no-leader-only", "--timeout=10", "--format=json"}

// Observe reads the state of OVN from the cluster behind t and returns it as a
// *[State]. Virga calls it each time it reads a cluster to build the model. The
// model c has the parts of the incusos and the cluster module then. Observe
// doesn't use the last parameter, because this module keeps no document about a
// cluster.
//
// Observe reads the host name and the OVN service of every node from the
// IncusOS API of the node. If the cluster uses OVN, it also reads:
//
//   - The OVN networks of every project, and each network on each member that
//     is online.
//   - The instance of each central. Observe takes it from the Earlier of t when
//     that model has it. Otherwise it reads the state of the instances and
//     looks for the address of the central.
//   - Both databases on each central, with ovs-appctl in the instance of the
//     central.
//   - The chassis, with ovn-sbctl in the first central whose southbound
//     database has a leader.
//
// Each read has the time limit [module.RequestTimeout]. When a read fails,
// Observe puts the reason into the Unread field beside what it didn't read, and
// the checks report it. Observe returns an error only when ctx ended.
func (Module) Observe(ctx context.Context, t *module.Target, c *model.Cluster, _ json.RawMessage) (any, error) {
	s := &State{Connection: connectionOf(c), Centrals: []Central{}, Chassis: []Chassis{}, Networks: []Network{}}

	var wg sync.WaitGroup

	wg.Go(func() { s.Nodes = observeNodes(ctx, t, c) })

	if s.Connection != "" {
		wg.Go(func() { s.Networks, s.NetworksUnread = observeNetworks(ctx, t, c) })
		wg.Go(func() { observeCentrals(ctx, t, c, s) })
	}

	wg.Wait()

	// A cancelled observation is no model, rather than one where nothing answered.
	err := ctx.Err()
	if err != nil {
		return nil, err
	}

	return s, nil
}

// observeNodes reads the OVN service of every node of c.
func observeNodes(ctx context.Context, t *module.Target, c *model.Cluster) map[string]Node {
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		nodes = map[string]Node{}
	)

	for name := range c.Nodes {
		wg.Go(func() {
			n := observeNode(ctx, t, c, name)

			mu.Lock()
			defer mu.Unlock()

			nodes[name] = n
		})
	}

	wg.Wait()

	return nodes
}

// observeNode reads node's host name and its OVN service within RequestTimeout, and nothing of one the incusos module couldn't read.
func observeNode(ctx context.Context, t *module.Target, c *model.Cluster, node string) Node {
	unread := incusos.From(c).Nodes[node].Unread
	if unread != "" {
		return Node{Unread: unread}
	}

	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	client, err := incusos.NodeClient(t.To(c, node), c, node)
	if err != nil {
		return Node{Unread: err.Error()}
	}

	var root struct {
		Environment struct {
			Hostname string `json:"hostname"`
		} `json:"environment"`
	}

	err = client.Get(ctx, "/1.0", &root)
	if err != nil {
		return Node{Unread: module.WhyUnread(ctx, "the read of its host name", err)}
	}

	n := Node{Hostname: root.Environment.Hostname}

	var service osapi.ServiceOVN

	err = client.Get(ctx, servicePath, &service)
	if err != nil {
		n.Unread = module.WhyUnread(ctx, "the OVN service's read", err)

		return n
	}

	n.Service = serviceOf(service.Config)

	return n
}

// serviceOf is what the model has of config. Of its key that is whether there is one.
func serviceOf(config osapi.ServiceOVNConfig) Service {
	return Service{
		Enabled:        config.Enabled,
		Database:       config.Database,
		TunnelAddress:  config.TunnelAddress,
		TunnelProtocol: config.TunnelProtocol,
		TLS:            config.TLSClientKey != "",
	}
}

// observeCentrals sets the centrals that s's connection names, with their rafts, and the chassis on s.
func observeCentrals(ctx context.Context, t *module.Target, c *model.Cluster, s *State) {
	hosts, err := addresses(s.Connection)
	if err != nil {
		s.Unread, s.ChassisUnread = err.Error(), err.Error()

		return
	}

	s.Centrals, s.Outside = findCentrals(ctx, t, c, hosts)
	readRafts(ctx, t, c, s.Centrals)
	s.Chassis, s.ChassisUnread = observeChassis(ctx, t, c, s.Centrals)
}

// findCentrals are the centrals at hosts, each with its instance or why none that runs is known. outside is set when a search settled that none is in an instance of the cluster. It reads the instances only for those the run's last observation doesn't tell of.
func findCentrals(ctx context.Context, t *module.Target, c *model.Cluster, hosts []string) (centrals []Central, outside bool) {
	local := cluster.From(c)
	if local.Unread != "" {
		for _, host := range hosts {
			centrals = append(centrals, Central{Address: host, Unread: "the instances weren't read: " + local.Unread})
		}

		return centrals, false
	}

	found := knownInstances(t, c)
	unknown := slices.DeleteFunc(slices.Clone(hosts), func(host string) bool { return found[host].Instance != nil })
	settled := false

	if len(unknown) > 0 && slices.ContainsFunc(local.Instances, func(i cluster.Instance) bool { return i.Status != api.Stopped.String() }) {
		var searched map[string]cluster.Holder

		searched, settled = cluster.HoldersOf(ctx, t, c, "a central's", unknown)
		maps.Copy(found, searched)
	}

	for _, host := range hosts {
		centrals = append(centrals, centralAt(host, found[host]))
	}

	if slices.ContainsFunc(centrals, func(central Central) bool { return central.Instance != "" }) {
		return centrals, false
	}

	markSilent(centrals, found)

	return centrals, settled
}

// markSilent sets why centrals, none of which is in a known instance, are unread where found has instances that show no address.
func markSilent(centrals []Central, found map[string]cluster.Holder) {
	var addresses, silent []string

	for _, central := range centrals {
		holder := found[central.Address]
		if len(holder.Silent) > 0 {
			addresses, silent = append(addresses, central.Address), holder.Silent
		}
	}

	for i, central := range centrals {
		if slices.Contains(addresses, central.Address) {
			centrals[i].Unread = mayHave(silent, addresses)
		}
	}
}

// mayHave is why it isn't known which instance has addresses while those of silent, as project/name, run and show none.
func mayHave(silent, addresses []string) string {
	text := "%s runs and shows no address, so it may have %s. Stop it, or have Incus see its address, as with the incus-agent in a virtual machine"
	if len(silent) > 1 {
		text = "%s run and show no address, so one of them may have %s. Stop them, or have Incus see their addresses, as with the incus-agent in a virtual machine"
	}

	return fmt.Sprintf(text, cluster.Enumerated(silent), strings.Join(addresses, " or "))
}

// knownInstances are the instances the run's last observation had for the centrals of the same connection, by address, as c lists them now.
func knownInstances(t *module.Target, c *model.Cluster) map[string]cluster.Holder {
	known := map[string]cluster.Holder{}

	if t.Earlier == nil || !t.Earlier.HasPart(moduleName) || From(t.Earlier).Connection != connectionOf(c) {
		return known
	}

	instances := cluster.From(c).Instances

	for _, central := range From(t.Earlier).Centrals {
		at := slices.IndexFunc(instances, func(i cluster.Instance) bool { return i.Project == central.Project && i.Name == central.Instance })
		if at >= 0 {
			known[central.Address] = cluster.Holder{Instance: &instances[at]}
		}
	}

	return known
}

// notRunning begins why a central is unread whose address no running instance has. Any other reason says that its instance isn't known.
const notRunning = "no running instance has the address "

// unknown is why it isn't known which instance has central's address, "" when it is or no running instance has it.
func (central Central) unknown() string {
	if strings.HasPrefix(central.Unread, notRunning) {
		return ""
	}

	return central.Unread
}

// centralAt is the central at host, whose instance is holder's. One without an instance that runs is unread.
func centralAt(host string, holder cluster.Holder) Central {
	central := Central{Address: host, Unread: holder.Unread}

	i := holder.Instance
	if i != nil {
		central.Project, central.Instance, central.Member = i.Project, i.Name, i.Member
	}

	if central.Unread == "" && (i == nil || !cluster.IsRunning(i.Status)) {
		central.Unread = notRunning + host
	}

	return central
}

// observeChassis reads the chassis within RequestTimeout from the first of centrals whose southbound database has a leader, since one without refuses the connection. When they can't be read there are none, and unread says why.
func observeChassis(ctx context.Context, t *module.Target, c *model.Cluster, centrals []Central) (chassis []Chassis, unread string) {
	at := slices.IndexFunc(centrals, func(central Central) bool { return central.Southbound.led() })
	if at < 0 {
		return []Chassis{}, "no central that was read has a leader of its southbound database"
	}

	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	srv, err := t.Cluster(ctx, c)
	if err == nil {
		chassis, err = readChassis(ctx, srv, centrals[at])
	}

	if err != nil {
		return []Chassis{}, module.WhyUnread(ctx, "the chassis' read", err)
	}

	return chassis, ""
}

// readChassis are the chassis in central's southbound database, by host name, then name.
func readChassis(ctx context.Context, srv incus.InstanceServer, central Central) ([]Chassis, error) {
	rows, err := readTable(ctx, srv, central, "Chassis", "name", "hostname")
	if err != nil {
		return nil, err
	}

	encaps, err := readTable(ctx, srv, central, "Encap", "chassis_name", "ip")
	if err != nil {
		return nil, err
	}

	tunnels := map[string][]string{} // by chassis
	for _, row := range encaps {
		name := row[0].text()
		tunnels[name] = append(tunnels[name], row[1]...)
	}

	chassis := []Chassis{}

	for _, row := range rows {
		name := row[0].text()

		// A chassis has a tunnel for each protocol it takes, all from one address.
		slices.Sort(tunnels[name])
		chassis = append(chassis, Chassis{Name: name, Hostname: row[1].text(), Addresses: append([]string{}, slices.Compact(tunnels[name])...)})
	}

	slices.SortFunc(chassis, func(a, b Chassis) int {
		return cmp.Or(strings.Compare(a.Hostname, b.Hostname), strings.Compare(a.Name, b.Name))
	})

	return chassis, nil
}

// cell is a column of a row as ovn-sbctl prints it: a string, or ["set", […]] for several of them or none.
type cell []string

// UnmarshalJSON reads either form.
func (c *cell) UnmarshalJSON(data []byte) error {
	var one string

	err := json.Unmarshal(data, &one)
	if err == nil {
		*c = cell{one}

		return nil
	}

	var (
		several []string
		set     = [2]any{new(string), &several}
	)

	err = json.Unmarshal(data, &set)
	if err != nil {
		return err
	}

	*c = several

	return nil
}

// text is the cell's values as one.
func (c cell) text() string {
	return strings.Join(c, ", ")
}

// readTable are the rows of table in central's southbound database, each with a cell for each of columns.
func readTable(ctx context.Context, srv incus.InstanceServer, central Central, table string, columns ...string) ([][]cell, error) {
	output, err := run(ctx, srv, central, append(slices.Clone(listTable), "--columns="+strings.Join(columns, ","), "list", table))
	if err != nil {
		return nil, err
	}

	var printed struct {
		Data [][]cell `json:"data"`
	}

	err = json.Unmarshal([]byte(output), &printed)
	if err != nil {
		return nil, fmt.Errorf("the table %s: %w", table, err)
	}

	for _, row := range printed.Data {
		if len(row) != len(columns) {
			return nil, fmt.Errorf("the table %s: a row has %d columns and not %d", table, len(row), len(columns))
		}
	}

	return printed.Data, nil
}
