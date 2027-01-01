package cluster

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/lxc/incus/v7/shared/cliconfig"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
)

// RemoveArgs are the arguments of [Remove], which is the command virga cluster
// remove.
type RemoveArgs struct {
	// Member is the name of the member to remove.
	Member string `arg:"member" help:"The member to remove"`
}

// Remover is a module that takes part in the removal of a member, which is the
// operation [Remove].
type Remover interface {
	// RemoveMember adds to the plan p what the module does when the member
	// a.Member is out of the cluster. The steps before it remove the member
	// from the cluster and, for a real cluster, take its address out of the
	// remote of the Incus client.
	//
	// Virga calls RemoveMember while it makes the plan, and c is the model
	// that the plan is made from. So c still has a.Member as a member, with
	// what the cluster knew about it.
	RemoveMember(p *plan.Plan, c *model.Cluster, a RemoveArgs)
}

// Remove is the operation behind virga cluster remove. It removes a member that
// is lost for good from the cluster, by force. Incus deletes the instances and
// the custom volumes of the member with it.
//
// The gates of its plan refuse a member that still answers, and a removal that
// leaves the database of the cluster without a majority. One step removes the
// member. For a real cluster, a second step takes the address of the member out
// of the remote of the Incus client. Then Virga calls [Remover.RemoveMember] of
// each module.
//
// Remove.With(RemoveArgs{Member: "node-1"}) returns the intent to run the
// operation, for a test.
var Remove = op.New(removeSpec)

// removeSpec is what declares Remove: its help and its plan.
var removeSpec = op.Spec[RemoveArgs]{
	Name:    "remove",
	Summary: "Remove a member that is lost for good",
	Description: `Remove a member that is lost for good. Incus deletes the member's instances and custom
volumes from the cluster, and with them the data that was on its local storage pools.
The plan lists all of them before anything changes.

A member that still answers isn't lost, so its removal is refused. Virga tries its
Incus, and its IncusOS API in every way that it can. The member's status must be
Offline, Evacuated, Evacuating or Restoring. A member keeps one of the last three if it
dies during maintenance.

The removal is also refused if the cluster's database would lose its majority. The
member can't take part any more, so Incus removes it by force. Another voter counts toward
the majority when it is online, or when it is evacuated and its own Incus answers.

If your Incus client's remote for a real cluster has the address of this member, Virga
changes it to the address of another one. A system-wide remote is left as it is.`,
	Examples: []string{"virga cluster remove node-1", "virga cluster remove node-1 --dry-run"},
	Plan:     planRemove,
	TakesPart: func(m module.Module) bool {
		_, ok := m.(Remover)

		return ok
	},
}

// planRemove removes a.Member by force through the members online, notes a fallback listener it couldn't try and what the removal deletes, and, on a real cluster, repoints the client's remote off it.
func planRemove(p *plan.Plan, c *model.Cluster, a RemoveArgs) {
	member := a.Member

	p.Gate(member+" is lost", isLost(c, member))
	p.Gate("the database keeps a majority without "+member, keepsMajority(member))

	if incusos.FallbackUntried(c, member) {
		p.Note(fallbackNote(c, member))
	}

	p.Summary("removes " + member + " from the cluster by force")
	notesDeleted(p, c, member)

	p.Step(removeStep(c, member))

	if !incusos.From(c).Virtual {
		p.Step(repointStep(c, member))
	}

	for _, h := range plan.Hooks[Remover](p) {
		h.RemoveMember(p, c, a)
	}

	p.Post(member+" isn't a member", removed(member))
	p.Post("no trusted certificate is named "+member, noCertificateNamed(member))
}

// fallbackNote says what the observation tried of the fallback listener of member, whose own port it didn't know.
func fallbackNote(c *model.Cluster, member string) string {
	tried := "couldn't be tried on its fallback listener, whose port no node reports"

	ports := incusos.From(c).Nodes[member].FallbackTried
	if len(ports) > 0 {
		names := make([]string, len(ports))
		for i, port := range ports {
			names[i] = strconv.Itoa(port)
		}

		noun := "port"
		if len(ports) > 1 {
			noun = "ports"
		}

		tried = "was tried on its fallback listener at the " + noun + " that other nodes report, " + Enumerated(names) + ", and nothing answered. Its own port isn't known"
	}

	return fmt.Sprintf("IncusOS on %s %s. A node whose Incus died while IncusOS runs answers only there, so check %s is down before you confirm", member, tried, member)
}

// maintenance are the statuses Incus gives a member under maintenance before it looks at the heartbeat, so a member that dies in one keeps it.
var maintenance = []model.MemberStatus{Evacuated, model.Evacuating, model.Restoring}

// isLost holds when member is a member of planned, and is either gone from the cluster, as a resume finds it, or Offline or under maintenance with nothing answering for it, at its address or on its IncusOS API by any route.
func isLost(planned *model.Cluster, member string) model.Check {
	_, wasMember := planned.Members[member]

	return func(c *model.Cluster) error {
		err := formed(c)

		switch {
		case err != nil:
			return err
		case !wasMember:
			return fmt.Errorf("%s isn't a member of the cluster", member)
		}

		m, ok := c.Members[member]
		if !ok {
			return nil
		}

		n, probed := From(c).Nodes[member]
		o, observed := incusos.From(c).Nodes[member]

		switch {
		case m.Status != Offline && !slices.Contains(maintenance, m.Status):
			return fmt.Errorf("%s is %s, and a member that answers isn't lost", member, m.Status)
		case !probed:
			return fmt.Errorf("nothing probed %s's address, so it may still answer", member)
		case n.Answers:
			return fmt.Errorf("Incus answers at %s, so %s isn't lost", c.Nodes[member].Address, member)
		case !observed:
			return fmt.Errorf("IncusOS on %s wasn't observed, so it may still answer", member)
		case o.Unread == "" || o.Route != "":
			return fmt.Errorf("IncusOS on %s answers by route %s, so %s isn't lost. Its Incus may only need a restart", member, o.Route, member)
		}

		return nil
	}
}

// keepsMajority holds when the cluster is formed and more than half of its database voters other than member are Online and not silent, or Evacuated with their own Incus answering.
func keepsMajority(member string) model.Check {
	return func(c *model.Cluster) error {
		members, err := c.MemberNames()
		if err != nil {
			return err
		}

		nodes := From(c).Nodes
		// Where no member's address answers, as through one forwarded port, silence there says nothing.
		probed := slices.ContainsFunc(members, func(name string) bool { return nodes[name].Answers })
		voters, online := 0, 0

		var unanswered []string

		for _, name := range members {
			m := c.Members[name]
			if name == member || !votes(m) {
				continue
			}

			voters++

			n, asked := nodes[name]
			silent := probed && asked && n.Unresolved == "" && !n.Answers

			// Incus lists a member that just went down as Online for a moment longer.
			switch {
			case silent:
				unanswered = append(unanswered, name)
			case m.Status == Online, m.Status == Evacuated && n.Answers && n.Unread == "" && n.Clustered:
				online++
			}
		}

		majority := voters/2 + 1
		if online >= majority {
			return nil
		}

		err = fmt.Errorf("without %s, %d of %d database voters left are online or answer while evacuated, and a majority needs %d", member, online, voters, majority)
		if len(unanswered) > 0 {
			err = fmt.Errorf("%w. Nothing answers for %s", err, strings.Join(unanswered, " or "))
		}

		return err
	}
}

// votes reports whether m is a voter of the cluster's database.
func votes(m model.Member) bool {
	return slices.Contains(m.Roles, "database") || slices.Contains(m.Roles, "database-leader")
}

// removed holds when the cluster is formed and member isn't a member of it.
func removed(member string) model.Check {
	return func(c *model.Cluster) error {
		members, err := c.MemberNames()
		if slices.Contains(members, member) {
			return fmt.Errorf("%s is still a member", member)
		}

		return err
	}
}

// noCertificateNamed holds when the cluster's trust store, once read, has no certificate named name.
func noCertificateNamed(name string) model.Check {
	return func(c *model.Cluster) error {
		s := From(c)
		err := formed(c)

		switch {
		case err != nil:
			return err
		case s.Unread != "":
			return fmt.Errorf("the cluster's trust store wasn't read: %s", s.Unread)
		}

		var named []string

		for _, cert := range s.Certificates {
			if cert.Name == name {
				named = append(named, cert.Fingerprint)
			}
		}

		if len(named) > 0 {
			return fmt.Errorf("the trust store has the certificate %s named %s", strings.Join(named, ", "), name)
		}

		return nil
	}
}

// deleted is how many instances and custom volumes a removal deletes, one at least.
func deleted(instances, volumes int) string {
	var parts []string

	if instances > 0 {
		parts = append(parts, numbered(instances, "1 instance", "%d instances"))
	}

	if volumes > 0 {
		parts = append(parts, numbered(volumes, "1 custom volume", "%d custom volumes"))
	}

	return strings.Join(parts, " and ")
}

// notesDeleted notes and sums up from c what the forced removal of member deletes: its instances and custom volumes, and the data of those on its local pools.
func notesDeleted(p *plan.Plan, c *model.Cluster, member string) {
	s := From(c)
	if s.Unread != "" {
		p.Note("the cluster's instances weren't read, so what the forced removal deletes is unknown: " + s.Unread)
		p.Caution("what it deletes with " + member + " isn't known")

		return
	}

	instances := slices.DeleteFunc(sortedInstances(c), func(i Instance) bool { return i.Member != member })
	volumes := slices.DeleteFunc(slices.Clone(s.Volumes), func(v Volume) bool { return v.Member != member })

	switch {
	case len(instances) > 0 || len(volumes) > 0:
		p.Note(fmt.Sprintf("the forced removal deletes the instances and custom volumes on %s from the cluster, and the data of those on %s's local pools with them:", member, member))
		p.Caution(fmt.Sprintf("deletes %s from the cluster, and what %s's local pools have of them is lost", deleted(len(instances), len(volumes)), member))
	case s.VolumesUnread != "":
		p.Note(member + " has no instances, and whether it has custom volumes isn't known")
	default:
		p.Note(member + " has no instances and no custom volumes, so the forced removal deletes none")
	}

	for _, i := range instances {
		p.Note(s.instanceNote(i))
	}

	for _, v := range volumes {
		verb := "loses"
		if s.remote(v.Pool) {
			verb = "keeps"
		}

		p.Note(fmt.Sprintf("custom volume %s/%s %s its data on pool %s", v.Project, v.Name, verb, v.Pool))
	}

	if s.VolumesUnread != "" {
		p.Caution("which custom volumes on " + member + " it deletes isn't known, since the pools' volumes weren't all listed")
		p.Note("the pools' volumes weren't all listed, so some instances' pools and some custom volumes the forced removal deletes may be missing here: " + s.VolumesUnread)
	}
}

// instanceNote says what the forced removal does to i's data: it is lost on i's local pools, kept on the remote ones, and unknown when what was read can't tell.
func (s *State) instanceNote(i Instance) string {
	if s.PoolsUnread != "" || (s.VolumesUnread != "" && len(i.Pools) == 0) {
		return unknownData(i)
	}

	if len(i.Pools) == 0 {
		return i.ref() + " has no volume"
	}

	remote := slices.DeleteFunc(slices.Clone(i.Pools), func(pool string) bool { return !s.remote(pool) })
	local := slices.DeleteFunc(slices.Clone(i.Pools), s.remote)

	var parts []string

	if len(local) > 0 {
		parts = append(parts, "loses its data on pool "+strings.Join(local, ", "))
	}

	if len(remote) > 0 {
		parts = append(parts, "keeps its volumes on pool "+strings.Join(remote, ", "))
	}

	return i.ref() + " " + strings.Join(parts, ", and ")
}

// unknownData says that whether i keeps its data isn't known, naming the pools it is listed with.
func unknownData(i Instance) string {
	data := "its data"
	if len(i.Pools) > 0 {
		data += " on pool " + strings.Join(i.Pools, ", ")
	}

	return fmt.Sprintf("%s: whether %s is kept isn't known", i.ref(), data)
}

// remote reports whether the volumes of pool live off the members. A pool without a driver is local.
func (s *State) remote(pool string) bool {
	return s.Drivers[pool].Remote
}

// removeStep deletes member from the cluster by force, through the first of c's members online that answers.
func removeStep(c *model.Cluster, member string) plan.Step {
	members := onlineMembers(c)

	return plan.Step{
		Name: "remove " + member,
		Say:  fmt.Sprintf("remove %s from the cluster by force, DELETE /1.0/cluster/members/%s?force=1", member, member),
		Do: func(ctx context.Context, a *plan.Action) error {
			srv, _, err := reach(ctx, a.Target, members)
			if err != nil {
				return err
			}

			return answered(nil, srv.DeleteClusterMember(member, true))
		},
		Done: removed(member),
	}
}

// repointStep drops member's address from the Incus client's remote of the cluster, pointing it at c's first member online when none is left.
func repointStep(c *model.Cluster, member string) plan.Step {
	address := "https://" + c.Nodes[member].Address

	fallback := ""

	online := onlineMembers(c)
	if len(online) > 0 {
		fallback = "https://" + online[0]
	}

	return plan.Step{
		Name: "repoint the client's remote off " + member,
		Say:  fmt.Sprintf("drop %s from the addresses of the Incus client's remote, adding %s when none is left, and save the client's configuration. A system-wide remote is left as it is", address, fallback),
		Do: func(_ context.Context, a *plan.Action) error {
			return repoint(a, address, fallback)
		},
	}
}

// repoint drops address from the addresses of the target's remote and from its last working address, adding fallback when none is left, and saves the client's configuration. It leaves a system-wide remote as it is, since the client's save doesn't write one.
func repoint(a *plan.Action, address, fallback string) error {
	name, path := a.Target.Name, a.Target.Config
	if path == "" {
		return fmt.Errorf("target %s names no Incus client configuration to repoint", name)
	}

	conf, err := cliconfig.LoadConfig(path)
	if err != nil {
		return fmt.Errorf("the Incus client's configuration %s: %w", path, err)
	}

	r, ok := conf.Remotes[name]
	if !ok {
		return fmt.Errorf("the Incus client's configuration %s has no remote %s", path, name)
	}

	if r.Global {
		a.Say(leftGlobal(name, conf.GlobalConfigPath("config.yml"), address, r.Addrs))

		return nil
	}

	addresses := slices.DeleteFunc(slices.Clone(r.Addrs), func(addr string) bool { return addr == address })
	if len(addresses) == len(r.Addrs) && r.LastWorkingAddr != address {
		a.Say(fmt.Sprintf("remote %s doesn't name %s, so the client's configuration is left as it is", name, address))

		return nil
	}

	if len(addresses) == 0 {
		if fallback == "" {
			return fmt.Errorf("remote %s is at %s alone and no member is online to point it at", name, address)
		}

		addresses = []string{fallback}
	}

	r.Addrs = addresses
	if r.LastWorkingAddr == address {
		r.LastWorkingAddr = ""
	}

	conf.Remotes[name] = r

	err = saveConfig(conf, path)
	if err != nil {
		return fmt.Errorf("saving the Incus client's configuration %s: %w", path, err)
	}

	a.Say(fmt.Sprintf("dropped %s from remote %s, which is now at %s", address, name, strings.Join(addresses, ", ")))

	return nil
}

// leftGlobal says that the system-wide remote name, of the file at path, is left as it is, and what it costs when addrs still have address.
func leftGlobal(name, path, address string, addrs []string) string {
	at := slices.Index(addrs, address)
	if at < 0 {
		return fmt.Sprintf("remote %s is system-wide, in %s, and doesn't name %s, so it is left as it is", name, path, address)
	}

	left := fmt.Sprintf("remote %s is system-wide, in %s, so it is left as it is. It still has %s", name, path, address)
	take := fmt.Sprintf(". Take %s out of the remote in %s", address, path)

	if at == 0 {
		return left + fmt.Sprintf(" as its first address, so the incus client tries %s first and walks past it, and so do the scripts and the tofu that Virga starts with the remote", address) + take
	}

	return left + ", which the incus client tries only when no address before it answers" + take
}

// saveConfig replaces the file at path with conf, as replaceFile does.
func saveConfig(conf *cliconfig.Config, path string) error {
	return replaceFile(path, conf.SaveConfig)
}

// replaceFile replaces the file at path, a link's target when it is a symlink, with what write puts in a file beside it, which is synced and renamed over it, so a write cut off halfway leaves the old file. It keeps the old file's mode, and a new file has mode 0600.
func replaceFile(path string, write func(temp string) error) error {
	mode := fs.FileMode(0o600)

	_, err := os.Lstat(path)
	if !errors.Is(err, fs.ErrNotExist) {
		path, err = filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}

		info, err := os.Stat(path)
		if err != nil {
			return err
		}

		mode = info.Mode().Perm()
	}

	dir := filepath.Dir(path)

	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}

	_ = f.Close()

	defer os.Remove(f.Name()) // gone once renamed

	err = write(f.Name())
	if err == nil {
		err = os.Chmod(f.Name(), mode)
	}

	if err == nil {
		err = flush(f.Name())
	}

	if err == nil {
		err = os.Rename(f.Name(), path)
	}

	if err != nil {
		return err
	}

	return flush(dir)
}

// flush syncs the file or directory at path to disk.
func flush(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}

	defer f.Close()

	return f.Sync()
}
