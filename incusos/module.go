package incusos

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net"
	"net/http"
	"path"
	"slices"
	"strconv"
	"sync"
	"time"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	incustls "github.com/lxc/incus/v7/shared/tls"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
)

// virtualFallbackPort is the port a virtual node's fallback listener is fixed to at install.
const virtualFallbackPort = "8445"

// journalEntries is how many entries of each journal a diagnosis shows.
const journalEntries = 20

// Module is the incusos module. It has no fields. Add a value of it to the
// Modules of your [hosaka.cc/virga.Setup]:
//
//	Modules: []module.Module{incusos.Module{}, cluster.Module{}},
//
// Besides [module.Module], it implements [module.Observer], [module.Checker],
// [module.Diagnoser], [module.StatusColumns], [module.StatusOwner] and
// [module.Differ]. It owns the operations [Reboot] and [Update] and the command
// virga incusos media.
// Virga calls its methods, and a module of your own doesn't.
type Module struct{}

var (
	_ module.Module        = Module{}
	_ module.Observer      = Module{}
	_ module.Checker       = Module{}
	_ module.Diagnoser     = Module{}
	_ module.StatusColumns = Module{}
	_ module.StatusOwner   = Module{}
	_ module.Differ        = Module{}
	_ op.Owner             = Module{}
	_ op.LocalOwner        = Module{}
)

// Name returns "incusos". That is the key of the module's part in the model and
// the word after virga in the module's commands.
func (Module) Name() string {
	return moduleName
}

// Reads returns nil, because the module reads no part of another module. It
// reads only the core of the model, which is the nodes, the server and the
// members.
func (Module) Reads() []string {
	return nil
}

// Observe reads the IncusOS API of every node of the model c and returns the
// part of the module, which is a *[State]. It reads all nodes at the same time,
// and each node has [module.RequestTimeout]. kept is the document that the
// module kept about the cluster, and it becomes the Kept of the State.
//
// A node that doesn't answer is no error. Its [Node] has the reason in Unread,
// and a check reports it.
//
// On a real cluster, Observe does two more things for a node that no route
// read. If the port of the node's fallback listener wasn't known, Observe tries
// the node on each port that the other nodes report for their own listeners.
// And if the node is still unread, its Node keeps the address of the listener
// from the Earlier of t.
//
// Observe returns an error when kept doesn't decode, when the certificates of t
// can't be read, and when ctx ended.
func (Module) Observe(ctx context.Context, t *module.Target, c *model.Cluster, kept json.RawMessage) (any, error) {
	var k Kept

	if len(kept) > 0 {
		err := json.Unmarshal(kept, &k)
		if err != nil {
			return nil, fmt.Errorf("what incusos kept: %w", err)
		}
	}

	fingerprint, err := t.Fingerprint()
	if err != nil {
		return nil, err
	}

	clients := map[string]*Client{}

	for name := range c.Nodes {
		clients[name], err = NodeClient(t.To(c, name), c, name)
		if err != nil {
			return nil, err
		}
	}

	s := &State{Virtual: t.Virtual, ClientFingerprint: fingerprint, Nodes: map[string]Node{}, Kept: k}

	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)

	for name, client := range clients {
		wg.Go(func() {
			n := observeNode(ctx, client)

			mu.Lock()
			defer mu.Unlock()

			s.Nodes[name] = n
		})
	}

	wg.Wait()

	if !t.Virtual {
		readByReportedPorts(ctx, t, c, clients, s.Nodes)
		keepFallbackAddresses(t, s.Nodes)
	}

	// A cancelled observation is no model, rather than one where nothing answered.
	err = ctx.Err()
	if err != nil {
		return nil, err
	}

	return s, nil
}

// readByReportedPorts tries each node no route of its client read and whose fallback port was unknown at its host on each port the nodes read report for their listeners, by the fallback route alone.
func readByReportedPorts(ctx context.Context, t *module.Target, c *model.Cluster, clients map[string]*Client, nodes map[string]Node) {
	ports := reportedPorts(withSay(c, nodes))
	if len(ports) == 0 {
		return
	}

	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		read = map[string]Node{}
	)

	for name, n := range nodes {
		host, _, err := net.SplitHostPort(c.Nodes[name].Address)
		if n.Unread == "" || endpoint(t, c, name).Fallback != "" || err != nil {
			continue
		}

		wg.Go(func() {
			n := readByFallback(ctx, clients[name].http, name, host, ports, n)

			mu.Lock()
			defer mu.Unlock()

			read[name] = n
		})
	}

	wg.Wait()
	maps.Copy(nodes, read)
}

// keepFallbackAddresses gives each node still unread the address of its fallback listener in t.Earlier, so the route outlasts an observation that leaves the node unread.
func keepFallbackAddresses(t *module.Target, nodes map[string]Node) {
	if t.Earlier == nil || !t.Earlier.HasPart(moduleName) {
		return
	}

	earlier := From(t.Earlier).Nodes

	for name, n := range nodes {
		if n.Unread != "" {
			n.Fallback.Address = earlier[name].Fallback.Address
			nodes[name] = n
		}
	}
}

// withSay are the nodes of nodes whose answers count for more than themselves: all but those c has on a certificate of their own, which have a say in their own join alone.
func withSay(c *model.Cluster, nodes map[string]Node) map[string]Node {
	counted := maps.Clone(nodes)
	maps.DeleteFunc(counted, func(name string, _ Node) bool { return c.Nodes[name].OwnCertificate != "" })

	return counted
}

// FallbackUntried reports whether the observation behind c didn't try the
// fallback listener of node at the node's own port, since neither an earlier
// model nor the node gave that port. FallbackTried of the node has the ports of
// other nodes that were tried in its place.
//
// A node whose Incus died while its IncusOS still runs answers only on its
// fallback listener. So when FallbackUntried reports true, the missing answer
// doesn't prove that the node is down.
//
// It reports false on an environment, and for a node that the part of this
// module doesn't have. It panics when c has no part of this module.
func FallbackUntried(c *model.Cluster, node string) bool {
	s := From(c)
	n, ok := s.Nodes[node]

	return !s.Virtual && ok && n.Unread != "" && n.Route == "" && n.Fallback.Address == ""
}

// reportedPorts are the ports of the fallback listeners of the nodes read, in order and none twice.
func reportedPorts(nodes map[string]Node) []int {
	var ports []int

	for _, n := range nodes {
		_, value, err := net.SplitHostPort(n.Fallback.Address)
		if n.Unread != "" || err != nil {
			continue
		}

		port, err := strconv.Atoi(value)
		if err == nil {
			ports = append(ports, port)
		}
	}

	slices.Sort(ports)

	return slices.Compact(ports)
}

// readByFallback is the node as its fallback listener at host answers, on the first of ports where one answers. Without an answer it is unread, with why each port didn't answer added.
func readByFallback(ctx context.Context, client *http.Client, name, host string, ports []int, unread Node) Node {
	unread.FallbackTried = ports

	for _, port := range ports {
		address := net.JoinHostPort(host, strconv.Itoa(port))

		n := observeNode(ctx, &Client{endpoint: Endpoint{Name: name, Fallback: address}, http: client})
		if n.Route != "" {
			return n
		}

		unread.Unread += fmt.Sprintf(", its fallback listener at %s: %s", address, n.Unread)
	}

	return unread
}

// DecodePart reads the part of the module from data, which is the JSON that a
// saved model has under "incusos". It returns a *[State]. It returns an error
// when data has a field that State doesn't have.
func (Module) DecodePart(data []byte) (any, error) {
	var s State

	err := model.UnmarshalStrict(data, &s)
	if err != nil {
		return nil, err
	}

	return &s, nil
}

// Checks returns the three checks of the module with their help texts:
// incusos.ready is [Ready], incusos.diagnosable is [Diagnosable] and
// incusos.trusted is [Trusted]. virga status runs them, and each one is a
// command of its own, such as virga incusos ready.
func (Module) Checks() []model.NamedCheck {
	return []model.NamedCheck{
		{
			Name:    "incusos.ready",
			Check:   Ready,
			Summary: "Check that IncusOS reports every node as ready",
			Covers: `The check passes when every node answers on its IncusOS API and reports that the system
is ready. It doesn't look at the nodes' status in the Incus cluster, which is what
virga cluster healthy checks.`,
		},
		{
			Name:    "incusos.diagnosable",
			Check:   Diagnosable,
			Summary: "Check that Virga could still reach every node if its Incus failed",
			Covers: `The IncusOS API of a node is normally reached through its Incus. When Incus fails to
start, IncusOS opens a second way in, the fallback listener. The check passes when the
fallback listener of every node has a fixed port and trusts the client certificate that
Virga uses. Without both, Virga can't read the logs of a node whose Incus failed.

It says nothing about whether a node has a problem now.`,
		},
		{
			Name:    "incusos.trusted",
			Check:   Trusted,
			Summary: "Check that IncusOS reports the security state of every node as trusted",
			Covers: `On a real cluster the check passes when IncusOS on every node reports its security state
as trusted. If a node reports it as degraded, the check fails and prints the reason that
IncusOS gives.

The virtual machines of an environment report it as degraded, because they have a TPM in
software and run the Incus agent. The check accepts these two reasons there, and no other.`,
		},
	}
}

// Operations returns the operations of the module, [Reboot] and [Update]. They
// are the commands virga incusos reboot and virga incusos update.
func (Module) Operations() []op.Definition {
	return []op.Definition{Reboot, Update}
}

// StatusColumns returns the columns that the module adds to the table of virga
// status:
//
//   - RELEASE is the release of IncusOS that runs.
//   - NEXT is the release that is staged, or "-" when none is.
//   - READY is "yes" or "no", as IncusOS reports it, or "no answer".
//   - ROUTE is the [Route] on which the IncusOS API of the node answered.
//   - FALLBACK is the address of the fallback listener, or "random port". The
//     word "untrusted" follows when the listener doesn't trust the client
//     certificate of the observation.
//
// A node that wasn't read has "-" in every column but READY.
func (Module) StatusColumns() []module.Column {
	return []module.Column{
		readColumn("RELEASE", "the IncusOS release that runs", func(_ *State, n Node) string { return n.Release }),
		readColumn("NEXT", "the IncusOS release that is staged. It is downloaded already, and the node starts it at its next reboot, whatever the reason for that reboot. - when none is staged", func(_ *State, n Node) string { return dash(n.NextRelease) }),
		{Header: "READY", Help: "whether IncusOS says that the system is ready, or no answer", Value: readiness},
		readColumn("ROUTE", "how Virga reached the node's IncusOS API: direct is at the node's own address, member is through another member, and fallback is through its fallback listener", func(_ *State, n Node) string { return string(n.Route) }),
		readColumn("FALLBACK", "the address of the fallback listener, which IncusOS opens when Incus fails to start. With random port or untrusted, Virga can't use it", fallbackListener),
	}
}

// readColumn is a column whose value is "-" for a node that wasn't read.
func readColumn(header, help string, value func(s *State, n Node) string) module.Column {
	return module.Column{Header: header, Help: help, Value: func(c *model.Cluster, node string) string {
		s := From(c)

		n, ok := s.Nodes[node]
		if !ok || n.Unread != "" {
			return "-"
		}

		return value(s, n)
	}}
}

func dash(value string) string {
	if value == "" {
		return "-"
	}

	return value
}

func readiness(c *model.Cluster, node string) string {
	n, ok := From(c).Nodes[node]

	switch {
	case !ok || n.Unread != "":
		return "no answer"
	case n.Ready:
		return "yes"
	default:
		return "no"
	}
}

// fallbackListener is the listener's address or "random port", followed by "untrusted" when it doesn't trust the observation's certificate.
func fallbackListener(s *State, n Node) string {
	value := n.Fallback.Address
	if value == "" {
		value = "random port"
	}

	if !slices.Contains(n.Fallback.Trusted, s.ClientFingerprint) {
		value += " untrusted"
	}

	return value
}

// Diagnose asks node on its IncusOS API and returns what it found. Virga calls
// it when a wait of an operation ran out of time.
//
// The first line says whether the API answers and by which route. If it
// answers, the next lines are the last 20 entries of the journal of incus-osd
// and of the journal of incus, from the current boot. All requests together
// have [module.RequestTimeout]. Answered is true in the result when a route
// answered.
func (Module) Diagnose(ctx context.Context, t *module.Target, c *model.Cluster, node string) module.Diagnosis {
	client, err := NodeClient(t.To(c, node), c, node)
	if err != nil {
		return module.Diagnosis{Lines: []string{"doesn't answer on its IncusOS API: " + err.Error()}}
	}

	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	err = client.Get(ctx, "/1.0", nil)
	if client.Route() == "" {
		return module.Diagnosis{Lines: []string{"doesn't answer on its IncusOS API: " + err.Error()}}
	}

	lines := []string{fmt.Sprintf("answers on its IncusOS API by the %s route", client.Route())}

	for _, unit := range []string{"incus-osd", "incus"} {
		lines = append(lines, unit+" journal:")

		entries, err := client.Journal(ctx, unit, journalEntries)
		if err != nil {
			entries = []string{err.Error()}
		}

		for _, entry := range entries {
			lines = append(lines, "  "+entry)
		}
	}

	return module.Diagnosis{Lines: lines, Answered: true}
}

// endpoint is where node's IncusOS API is reached: by the other members not offline when it's a member, and by its fallback listener once its port is known.
func endpoint(t *module.Target, c *model.Cluster, node string) Endpoint {
	e := Endpoint{Name: node, Address: c.Nodes[node].Address}

	_, member := c.Members[node]
	if member {
		e.Via, e.ViaMaintenance = via(c, node)
	}

	host, _, err := net.SplitHostPort(e.Address)
	port := fallbackPort(t, c, node)

	if err == nil && port != "" {
		e.Fallback = net.JoinHostPort(host, port)
	}

	return e
}

// via are the addresses of the members that can pass a request on to node, every other that isn't Offline: those Online or Blocked, and those under maintenance.
func via(c *model.Cluster, node string) (up, maintenance []string) {
	for _, other := range slices.Sorted(maps.Keys(c.Members)) {
		status := c.Members[other].Status

		switch {
		case other == node, status == model.Offline:
		case status == model.Online, status == model.Blocked:
			up = append(up, c.Nodes[other].Address)
		default:
			maintenance = append(maintenance, c.Nodes[other].Address)
		}
	}

	return up, maintenance
}

// fallbackPort is the port of node's fallback listener: the one a virtual node's install fixed, or for a real node the one t's earlier model has, else the one c has. "" when unknown.
func fallbackPort(t *module.Target, c *model.Cluster, node string) string {
	if t.Virtual {
		return virtualFallbackPort
	}

	for _, m := range []*model.Cluster{t.Earlier, c} {
		if m == nil || !m.HasPart(moduleName) {
			continue
		}

		_, port, err := net.SplitHostPort(From(m).Nodes[node].Fallback.Address)
		if err == nil {
			return port
		}
	}

	return ""
}

// observeNode reads the node within RequestTimeout, or records why it couldn't.
func observeNode(ctx context.Context, client *Client) Node {
	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	n, err := readNode(ctx, client)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("the read took over %s: %w", module.RequestTimeout, err)
		}

		return Node{Unread: err.Error(), Route: client.Route()}
	}

	n.Route = client.Route()

	return n
}

// root is what GET /1.0 says, as far as the module reads it.
type root struct {
	Environment struct {
		OSVersion     string `json:"os_version"`
		OSVersionNext string `json:"os_version_next"`
		SystemIsReady bool   `json:"system_is_ready"`
		Uptime        int64  `json:"uptime"`
	} `json:"environment"`
}

// systemUpdate is what GET /1.0/system/update says, with the state's fields the vendored struct lacks.
type systemUpdate struct {
	Config osapi.SystemUpdateConfig `json:"config"`
	State  struct {
		osapi.SystemUpdateState

		InProgress *bool  `json:"in_progress"` // from incus-osd cf98c0cf
		OSStatus   string `json:"os_status"`
	} `json:"state"`
}

// readNode reads every endpoint of the node's state, stopping at the first that fails. An application that fails is kept with the reason, and a boot id that does is left empty.
func readNode(ctx context.Context, client *Client) (Node, error) {
	var update systemUpdate

	// Read before /1.0, so a check that ends between the two is never seen as ended with nothing staged.
	err := client.Get(ctx, "/1.0/system/update", &update)
	if err != nil {
		return Node{}, err
	}

	var r root

	sent := time.Now()

	err = client.Get(ctx, "/1.0", &r)
	if err != nil {
		return Node{}, err
	}

	answered := time.Now()
	booted := answered.UTC().Add(-time.Duration(r.Environment.Uptime) * time.Second).Truncate(time.Second)
	// The uptime is read at some moment of the round trip, truncated to the second.
	spread := int64(math.Ceil(answered.Sub(sent).Seconds())) + 1

	var (
		provider osapi.SystemProvider
		apps     []string
		storage  osapi.SystemStorage
		security osapi.SystemSecurity
		fallback osapi.SystemFallbackListener
	)

	reads := []struct {
		path string
		out  any
	}{
		{"/1.0/system/provider", &provider},
		{"/1.0/applications", &apps},
		{"/1.0/system/storage", &storage},
		{"/1.0/system/security", &security},
		{"/1.0/system/fallback-listener", &fallback},
	}

	for _, read := range reads {
		err = client.Get(ctx, read.path, read.out)
		if err != nil {
			return Node{}, err
		}
	}

	trusted, err := fingerprints(fallback.Config.TrustedClientCertificates)
	if err != nil {
		return Node{}, err
	}

	applications := readApplications(ctx, client, apps)

	// Read last, so a journal that never answers takes no other read's time.
	bootID, err := client.BootID(ctx)
	if err != nil {
		bootID = ""
	}

	return Node{
		Release:     r.Environment.OSVersion,
		NextRelease: r.Environment.OSVersionNext,
		Ready:       r.Environment.SystemIsReady,
		Uptime:      r.Environment.Uptime,
		Booted:      booted,
		BootSpread:  spread,
		BootID:      bootID,
		Update: Updates{
			AutoReboot:     update.Config.AutoReboot,
			Channel:        update.Config.Channel,
			CheckFrequency: update.Config.CheckFrequency,
			Status:         update.State.Status,
			LastCheck:      update.State.LastCheck,
			NeedsReboot:    update.State.NeedsReboot,
			InProgress:     update.State.InProgress,
			OSStatus:       update.State.OSStatus,
		},
		Provider:     Provider{Name: provider.Config.Name, Config: withoutSecrets(provider.Config.Config)},
		Applications: applications,
		Drives:       drives(storage.State.Drives),
		Pools:        pools(storage.Config.Pools),
		Security: Security{
			SecureBoot: security.State.SecureBootEnabled,
			TPM:        string(security.State.TPMStatus),
			Trusted:    security.State.SystemStateIsTrusted,
			Status:     security.State.SystemStateStatus,
		},
		Fallback: Fallback{
			Active:     fallback.State.Active,
			Address:    fallback.Config.ListenAddress,
			Persistent: fallback.Config.Persistent,
			Trusted:    trusted,
		},
	}, nil
}

// readApplications reads each application GET /1.0/applications listed, by name. One that fails is kept with the reason.
func readApplications(ctx context.Context, client *Client, urls []string) map[string]Application {
	applications := map[string]Application{}

	for _, u := range urls {
		name := path.Base(u)

		var app osapi.Application

		err := client.Get(ctx, "/1.0/applications/"+name, &app)
		if err != nil {
			applications[name] = Application{Unread: err.Error()}

			continue
		}

		applications[name] = Application{
			Version:         app.State.Version,
			FriendlyVersion: app.State.FriendlyVersion,
			Pinned:          app.Config.PinCurrentVersions,
		}
	}

	return applications
}

// fingerprints are the fingerprints of PEM certificates.
func fingerprints(certificates []string) ([]string, error) {
	var out []string

	for _, certificate := range certificates {
		fingerprint, err := incustls.CertFingerprintStr(certificate)
		if err != nil {
			return nil, fmt.Errorf("a certificate the fallback listener trusts: %w", err)
		}

		out = append(out, fingerprint)
	}

	return out, nil
}

// withoutSecrets is config without the keys model.Secret names.
func withoutSecrets(config map[string]string) map[string]string {
	kept := map[string]string{}

	for key, value := range config {
		if !model.Secret(key) {
			kept[key] = value
		}
	}

	return kept
}

func drives(in []osapi.SystemStorageDrive) []Drive {
	var out []Drive

	for _, d := range in {
		out = append(out, Drive{ID: d.ID, Boot: d.Boot, MemberPool: d.MemberPool})
	}

	return out
}

func pools(in []osapi.SystemStoragePool) []Pool {
	var out []Pool

	for _, p := range in {
		var volumes []string

		var quotas map[string]int64

		for _, v := range p.Volumes {
			volumes = append(volumes, v.Name)

			if v.QuotaInBytes == 0 {
				continue
			}

			if quotas == nil {
				quotas = map[string]int64{}
			}

			quotas[v.Name] = int64(v.QuotaInBytes)
		}

		out = append(out, Pool{Name: p.Name, Type: p.Type, Drives: p.Devices, Volumes: volumes, Quotas: quotas})
	}

	return out
}
