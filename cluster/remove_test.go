package cluster_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/cliconfig"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
)

// removePlan is the plan of member's removal, built from c.
func removePlan(c *model.Cluster, member string) *plan.Plan {
	p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}})
	cluster.Remove.With(cluster.RemoveArgs{Member: member}).Plan(p, c)

	return p
}

// lost is c with node an Offline member that answers neither at its address nor on its IncusOS API.
func lost(c *model.Cluster, node string) *model.Cluster {
	memberAs(c, node, cluster.Offline, false)
	incusos.From(c).Nodes[node] = incusos.Node{Unread: "GET /1.0: no route to " + node + " answers"}

	return c
}

// voters is three formed nodes, each a database member and node-2 its leader.
func voters() *model.Cluster {
	c := formed(nodes(3), "node-1", "node-2", "node-3")

	for name, role := range map[string]string{"node-1": "database", "node-2": "database-leader", "node-3": "database"} {
		m := c.Members[name]
		m.Roles = []string{role}
		c.Members[name] = m
	}

	return c
}

// on is the instance default/<name> on member, with disks on pools.
func on(name, member string, pools ...string) cluster.Instance {
	return cluster.Instance{Project: "default", Name: name, Type: "container", Member: member, Status: "Running", Pools: pools}
}

func TestRemovePlan(t *testing.T) {
	c := lost(voters(), "node-1")
	p := removePlan(c, "node-1")

	requireNames(t, "gates", namesOf(p.Gates()), []string{"node-1 is lost", "the database keeps a majority without node-1"})
	requireHold(t, p.Gates(), c)
	requireNames(t, "entries", entryNames(p), []string{"remove node-1"})
	requireNames(t, "postconditions", namesOf(p.Posts()), []string{"node-1 isn't a member", "no trusted certificate is named node-1"})

	err := p.Validate()
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}

	incusos.From(c).Virtual = false
	requireNames(t, "entries on a real cluster", entryNames(removePlan(c, "node-1")), []string{"remove node-1", "repoint the client's remote off node-1"})
}

func TestRemoveGates(t *testing.T) {
	answering := lost(voters(), "node-1")
	cluster.From(answering).Nodes["node-1"] = cluster.Node{Answers: true, Unread: "the server doesn't trust the client certificate"}

	fallback := lost(voters(), "node-1")
	changeNode(fallback, "node-1", func(n *incusos.Node) { *n = incusos.Node{Route: incusos.RouteFallback, Release: release} })

	standby := lost(voters(), "node-1")
	m := standby.Members["node-1"]
	m.Roles = []string{"database-standby"}
	standby.Members["node-1"] = m

	evacuated := memberAs(lost(voters(), "node-1"), "node-1", cluster.Evacuated, false)

	majority := "the database keeps a majority without node-1"

	cases := []struct {
		c      *model.Cluster
		member string
		gate   string
		want   []string // nil when the gate holds
	}{
		{voters(), "node-1", "node-1 is lost", []string{"Online"}},
		{evacuated, "node-1", "node-1 is lost", nil},
		{answering, "node-1", "node-1 is lost", []string{"node-1:8443"}},
		{fallback, "node-1", "node-1 is lost", []string{"fallback", "restart"}},
		{lost(voters(), "node-1"), "node-9", "node-9 is lost", []string{"isn't a member"}},
		{memberAs(lost(voters(), "node-1"), "node-2", cluster.Offline, false), "node-1", majority, []string{"1 of 2"}},
		{standby, "node-1", majority, nil},
	}

	for _, tc := range cases {
		err := gateOf(t, removePlan(tc.c, tc.member), tc.gate)(tc.c)
		if tc.want == nil && err != nil {
			t.Fatalf("the gate %s: %v, want it to hold", tc.gate, err)
		}

		requireFails(t, err, tc.want...)
	}

	p := removePlan(lost(voters(), "node-1"), "node-1")
	removed := lost(voters(), "node-1")
	delete(removed.Members, "node-1")
	requireHold(t, p.Gates(), removed)
	requireHold(t, p.Posts(), removed)

	err := stepOf(t, p, "remove node-1").Done(removed)
	if err != nil {
		t.Fatalf("the step remove node-1 with node-1 gone from the members: %v, want it done", err)
	}

	cluster.From(removed).Unread = "connection refused"
	requireFails(t, gateOf(t, p, "the database keeps a majority without node-1")(model.New()), "no cluster")
	requireFails(t, p.Posts()[1].Check(removed), "connection refused")
}

func TestRemoveCountsAVoterThatJustWentDown(t *testing.T) {
	names := []string{"node-1", "node-2", "node-3", "node-4", "node-5"}
	majority := "the database keeps a majority without node-1"

	// justDown is five voters with node-1 lost, and node-4 and node-5 still listed Online with nothing answering at their addresses.
	justDown := func() *model.Cluster {
		c := formed(nodes(5), names...)
		for _, name := range names {
			m := c.Members[name]
			m.Roles = []string{"database"}
			c.Members[name] = m
		}

		lost(c, "node-1")
		memberAs(c, "node-4", cluster.Online, false)

		return memberAs(c, "node-5", cluster.Online, false)
	}

	c := justDown()
	requireError(t, gateOf(t, removePlan(c, "node-1"), majority)(c), "without node-1, 2 of 4 database voters left are online or answer while evacuated, and a majority needs 3. Nothing answers for node-4 or node-5")

	// Incus lists these two as they are, and something answers at both.
	memberAs(c, "node-4", cluster.Offline, true)
	memberAs(c, "node-5", cluster.Evacuated, true)
	// An accepted connection alone doesn't count an evacuated voter, and formed had set Clustered.
	cluster.From(c).Nodes["node-5"] = cluster.Node{Answers: true}
	requireError(t, gateOf(t, removePlan(c, "node-1"), majority)(c), "without node-1, 2 of 4 database voters left are online or answer while evacuated, and a majority needs 3")

	// As through one forwarded port, which leads to no member's own address.
	forwarded := justDown()
	for _, name := range names {
		memberAs(forwarded, name, forwarded.Members[name].Status, false)
	}

	unasked := justDown()
	delete(cluster.From(unasked).Nodes, "node-4")
	cluster.From(unasked).Nodes["node-5"] = cluster.Node{Unresolved: "node-5.lan"}

	for what, c := range map[string]*model.Cluster{"no member's address answering": forwarded, "node-4 and node-5 not asked": unasked} {
		err := gateOf(t, removePlan(c, "node-1"), majority)(c)
		if err != nil {
			t.Errorf("with %s the gate = %v, want it to go by the list", what, err)
		}
	}
}

func TestRemoveCountsAnEvacuatedVoterWhoseIncusAnswers(t *testing.T) {
	names := []string{"node-1", "node-2", "node-3", "node-4", "node-5"}
	majority := "the database keeps a majority without node-1"
	short := "without node-1, 2 of 4 database voters left are online or answer while evacuated, and a majority needs 3"

	// evacuated is five voters with node-1 lost, and node-4 and node-5 evacuated, each with the entry n in the cluster's part.
	evacuated := func(n cluster.Node) *model.Cluster {
		c := formed(nodes(5), names...)
		for _, name := range names {
			m := c.Members[name]
			m.Roles = []string{"database"}
			c.Members[name] = m
		}

		lost(c, "node-1")

		for _, name := range []string{"node-4", "node-5"} {
			memberAs(c, name, cluster.Evacuated, n.Answers)
			cluster.From(c).Nodes[name] = n
		}

		return c
	}

	c := evacuated(cluster.Node{Answers: true, Clustered: true})

	err := gateOf(t, removePlan(c, "node-1"), majority)(c)
	if err != nil {
		t.Errorf("with the Incus of node-4 and node-5 answering the gate = %v, want it to hold", err)
	}

	// As through one forwarded port, which leads to no member's own address.
	forwarded := evacuated(cluster.Node{})
	for _, name := range names {
		memberAs(forwarded, name, forwarded.Members[name].Status, false)
	}

	for what, c := range map[string]*model.Cluster{
		"an unread Incus":             evacuated(cluster.Node{Answers: true, Unread: "the read: context deadline exceeded"}),
		"an Incus that isn't formed":  evacuated(cluster.Node{Answers: true}),
		"no member's address answers": forwarded,
	} {
		t.Run(what, func(t *testing.T) {
			requireError(t, gateOf(t, removePlan(c, "node-1"), majority)(c), short)
		})
	}
}

func TestRemoveNotesWhatItDeletes(t *testing.T) {
	c := withInstances(lost(voters(), "node-1"),
		on("db", "node-1", "local"), on("ctl", "node-1", "linstor"), on("mix", "node-1", "linstor", "local"),
		on("bare", "node-1"), on("odd", "node-1", "gone"), on("web", "node-2", "local"))

	s := cluster.From(c)
	s.Drivers = map[string]cluster.Driver{"local": {Name: "zfs"}, "linstor": {Name: "linstor", Remote: true}}
	s.Volumes = []cluster.Volume{
		{Pool: "local", Project: "default", Name: "backup", Member: "node-1"},
		{Pool: "local", Project: "default", Name: "data", Member: "node-1"},
		{Pool: "local", Project: "default", Name: "elsewhere", Member: "node-2"},
	}

	requireNames(t, "notes", removePlan(c, "node-1").Notes(), []string{
		"the forced removal deletes the instances and custom volumes on node-1 from the cluster, and the data of those on node-1's local pools with them:",
		"default/bare has no volume",
		"default/ctl keeps its volumes on pool linstor",
		"default/db loses its data on pool local",
		"default/mix loses its data on pool local, and keeps its volumes on pool linstor",
		"default/odd loses its data on pool gone",
		"custom volume default/backup loses its data on pool local",
		"custom volume default/data loses its data on pool local",
	})

	s.VolumesUnread = "pool local: boom"
	notes := removePlan(c, "node-1").Notes()

	if !strings.Contains(notes[len(notes)-1], "may be missing") || !strings.Contains(notes[len(notes)-1], "boom") {
		t.Fatalf("with the volumes of local unread the notes are %q, want the last to say some may be missing, and why", notes)
	}

	requireNames(t, "notes with nothing on node-1", removePlan(lost(voters(), "node-1"), "node-1").Notes(),
		[]string{"node-1 has no instances and no custom volumes, so the forced removal deletes none"})

	s.PoolsUnread, s.VolumesUnread = "boom", "the pools weren't read: boom"
	s.Drivers, s.Volumes = map[string]cluster.Driver{}, []cluster.Volume{}

	requireNames(t, "notes with the pools unread", removePlan(c, "node-1").Notes(), []string{
		"the forced removal deletes the instances and custom volumes on node-1 from the cluster, and the data of those on node-1's local pools with them:",
		"default/bare: whether its data is kept isn't known",
		"default/ctl: whether its data on pool linstor is kept isn't known",
		"default/db: whether its data on pool local is kept isn't known",
		"default/mix: whether its data on pool linstor, local is kept isn't known",
		"default/odd: whether its data on pool gone is kept isn't known",
		"the pools' volumes weren't all listed, so some instances' pools and some custom volumes the forced removal deletes may be missing here: the pools weren't read: boom",
	})

	empty := lost(voters(), "node-1")
	cluster.From(empty).VolumesUnread = "pool local: boom"

	requireNames(t, "notes with nothing listed on node-1 and the volumes unread", removePlan(empty, "node-1").Notes(), []string{
		"node-1 has no instances, and whether it has custom volumes isn't known",
		"the pools' volumes weren't all listed, so some instances' pools and some custom volumes the forced removal deletes may be missing here: pool local: boom",
	})

	s.Unread = "boom"
	notes = removePlan(c, "node-1").Notes()

	if len(notes) != 1 || !strings.Contains(notes[0], "unknown") || !strings.Contains(notes[0], "boom") {
		t.Fatalf("with the instances unread the notes are %q, want one saying what is deleted is unknown, and why", notes)
	}
}

func TestRemoveNotesAnInstanceWhoseVolumesWereNotListed(t *testing.T) {
	c := withInstances(lost(voters(), "node-1"), on("app", "node-1"))
	requireNames(t, "notes with every volume listed", removePlan(c, "node-1").Notes()[1:], []string{"default/app has no volume"})

	cluster.From(c).VolumesUnread = "pool data: GET volumes: context deadline exceeded"
	notes := removePlan(c, "node-1").Notes()

	if !slices.Contains(notes, "default/app: whether its data is kept isn't known") || slices.ContainsFunc(notes, func(note string) bool { return strings.Contains(note, "has no volume") }) {
		t.Fatalf("with a volume list failed the notes are %q, want default/app's data unknown and no note of no volume", notes)
	}
}

func TestRemoveNotesAnUntriedFallback(t *testing.T) {
	want := "IncusOS on node-1 couldn't be tried on its fallback listener, whose port no node reports. A node whose Incus died while IncusOS runs answers only there, so check node-1 is down before you confirm"

	c := lost(voters(), "node-1")
	incusos.From(c).Virtual = false

	notes := removePlan(c, "node-1").Notes()
	if len(notes) == 0 || notes[0] != want {
		t.Fatalf("on a real cluster with no listener's port reported the notes are %q, want first %q", notes, want)
	}

	changeNode(c, "node-1", func(n *incusos.Node) { n.FallbackTried = []int{8445} })

	one := "IncusOS on node-1 was tried on its fallback listener at the port that other nodes report, 8445, and nothing answered. Its own port isn't known. A node whose Incus died while IncusOS runs answers only there, so check node-1 is down before you confirm"

	notes = removePlan(c, "node-1").Notes()
	if len(notes) == 0 || notes[0] != one {
		t.Fatalf("with node-1 tried on the one port of others the notes are %q, want first %q", notes, one)
	}

	changeNode(c, "node-1", func(n *incusos.Node) { n.FallbackTried = []int{8445, 9443} })

	tried := "IncusOS on node-1 was tried on its fallback listener at the ports that other nodes report, 8445 and 9443, and nothing answered. Its own port isn't known. A node whose Incus died while IncusOS runs answers only there, so check node-1 is down before you confirm"

	notes = removePlan(c, "node-1").Notes()
	if len(notes) == 0 || notes[0] != tried {
		t.Fatalf("with node-1 tried on the ports of others the notes are %q, want first %q", notes, tried)
	}

	changeNode(c, "node-1", func(n *incusos.Node) { n.Fallback.Address, n.FallbackTried = "10.0.0.11:8445", nil })

	notes = removePlan(c, "node-1").Notes()
	if slices.ContainsFunc(notes, func(note string) bool { return strings.Contains(note, "fallback listener") }) {
		t.Fatalf("with node-1's own listener's port known the notes are %q, want none about a listener", notes)
	}

	notes = removePlan(lost(voters(), "node-1"), "node-1").Notes()
	if slices.Contains(notes, want) {
		t.Fatalf("on a virtual cluster the notes are %q, want none about an untried listener", notes)
	}
}

func TestRemoveStep(t *testing.T) {
	node := fake.NewNode(t)
	node.Handle("/1.0", server("node-2", true))
	node.HandleFunc("/1.0/cluster/members/node-1", func(*http.Request) (int, any) { return http.StatusOK, nil })

	c := at(lost(voters(), "node-1"), "node-2", node)
	step := stepOf(t, removePlan(c, "node-1"), "remove node-1")
	a, _ := action(envTarget(t, []*fake.Node{node}))

	err := step.Do(t.Context(), a)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	deletes := slices.DeleteFunc(node.Requests(), func(r string) bool { return !strings.HasPrefix(r, "DELETE ") })
	requireNames(t, "DELETE requests", deletes, []string{"DELETE /1.0/cluster/members/node-1?force=1"})

	node.HandleFunc("/1.0/cluster/members/node-1", func(*http.Request) (int, any) { return http.StatusInternalServerError, "boom" })

	err = step.Do(t.Context(), a)
	if !plan.IsFinal(err) || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("Do with the member answering 500 = %v, want a final error with boom", err)
	}
}

// writeConfig writes an Incus client configuration at path with mode 0640.
func writeConfig(t *testing.T, path, content string) {
	t.Helper()

	err := os.WriteFile(path, []byte(content), 0o640)
	if err == nil {
		err = os.Chmod(path, 0o640)
	}

	if err != nil {
		t.Fatal(err)
	}
}

// remoteOf is the remote name of the configuration at path.
func remoteOf(t *testing.T, path, name string) cliconfig.Remote {
	t.Helper()

	conf, err := cliconfig.LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}

	return conf.Remotes[name]
}

func TestRepointTheRemote(t *testing.T) {
	t.Setenv("INCUS_GLOBAL_CONF", t.TempDir())

	c := lost(voters(), "node-1")
	incusos.From(c).Virtual = false

	for i, name := range []string{"node-1", "node-2", "node-3"} {
		c.Nodes[name] = model.Node{Address: fmt.Sprintf("10.0.0.1%d:8443", i+1)}
	}

	step := stepOf(t, removePlan(c, "node-1"), "repoint the client's remote off node-1")

	// repoint runs the step on the remote home of the configuration at path, and is what it said.
	repoint := func(path string) []string {
		t.Helper()

		a, got := action(&module.Target{Name: "home", Config: path})

		err := step.Do(t.Context(), a)
		if err != nil {
			t.Fatalf("Do: %v", err)
		}

		return got.said
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	writeConfig(t, path, `remotes:
  home:
    addr: https://10.0.0.11:8443,https://10.0.0.12:8443
    last_working_address: https://10.0.0.11:8443
  other:
    addr: https://10.0.0.11:8443
`)

	other := remoteOf(t, path, "other")

	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	repoint(path)

	home := remoteOf(t, path, "home")
	if !slices.Equal(home.Addrs, []string{"https://10.0.0.12:8443"}) || home.LastWorkingAddr != "" || !reflect.DeepEqual(remoteOf(t, path, "other"), other) {
		t.Fatalf("the saved home is %+v and other %+v, want home at https://10.0.0.12:8443 alone with no last working address and other as it was", home, remoteOf(t, path, "other"))
	}

	after, err := os.Stat(path)
	if err != nil || after.Mode().Perm() != 0o640 || os.SameFile(before, after) {
		t.Fatalf("the saved file is %v, %v, want a new file of mode 0640", after, err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("the directory holds %v, %v, want config.yml alone", entries, err)
	}

	writeConfig(t, path, "remotes:\n  home:\n    addr: https://10.0.0.11:8443\n")
	repoint(path)

	home = remoteOf(t, path, "home")
	if !slices.Equal(home.Addrs, []string{"https://10.0.0.12:8443"}) {
		t.Fatalf("with home at node-1 alone its addresses are %v, want node-2's", home.Addrs)
	}

	unnamed := "remotes:\n  home:\n    addr: https://10.0.0.13:8443\n"
	writeConfig(t, path, unnamed)
	said := repoint(path)

	data, err := os.ReadFile(path)
	if err != nil || string(data) != unnamed || len(said) != 1 || !strings.Contains(said[0], "doesn't name") {
		t.Fatalf("with home not naming node-1 the file is %q, %v and the step said %q, want it unchanged and said so", data, err, said)
	}

	elsewhere := filepath.Join(t.TempDir(), "incus.yml")
	writeConfig(t, elsewhere, "remotes:\n  home:\n    addr: https://10.0.0.11:8443,https://10.0.0.12:8443\n")

	link := filepath.Join(t.TempDir(), "config.yml")

	err = os.Symlink(elsewhere, link)
	if err != nil {
		t.Fatal(err)
	}

	repoint(link)

	target, err := os.Readlink(link)
	if err != nil || target != elsewhere || !slices.Equal(remoteOf(t, elsewhere, "home").Addrs, []string{"https://10.0.0.12:8443"}) {
		t.Fatalf("the link points at %q, %v and its target's home is %v, want the link kept and its target repointed", target, err, remoteOf(t, elsewhere, "home").Addrs)
	}

	a, _ := action(&module.Target{Name: "home"})
	requireFails(t, step.Do(t.Context(), a), "configuration")
}

func TestRepointLeavesAGlobalRemote(t *testing.T) {
	system := t.TempDir()
	t.Setenv("INCUS_GLOBAL_CONF", system)

	c := lost(voters(), "node-1")
	incusos.From(c).Virtual = false

	for i, name := range []string{"node-1", "node-2", "node-3"} {
		c.Nodes[name] = model.Node{Address: fmt.Sprintf("10.0.0.1%d:8443", i+1)}
	}

	step := stepOf(t, removePlan(c, "node-1"), "repoint the client's remote off node-1")

	global := filepath.Join(system, "config.yml")
	path := filepath.Join(t.TempDir(), "config.yml")
	left := "remote home is system-wide, in " + global + ", so it is left as it is. It still has https://10.0.0.11:8443"
	take := ". Take https://10.0.0.11:8443 out of the remote in " + global
	first := left + " as its first address, so the incus client tries https://10.0.0.11:8443 first and walks past it, and so do the scripts and the tofu that Virga starts with the remote" + take
	later := left + ", which the incus client tries only when no address before it answers" + take

	for _, tc := range []struct {
		addr, want string
	}{
		{"https://10.0.0.11:8443,https://10.0.0.12:8443", first},
		{"https://10.0.0.12:8443,https://10.0.0.11:8443", later},
		{"https://10.0.0.12:8443", "remote home is system-wide, in " + global + ", and doesn't name https://10.0.0.11:8443, so it is left as it is"},
	} {
		contents := map[string]string{
			global: "remotes:\n  home:\n    addr: " + tc.addr + "\n",
			path:   "remotes:\n  other:\n    addr: https://10.0.0.11:8443\n",
		}

		for file, content := range contents {
			writeConfig(t, file, content)
		}

		a, got := action(&module.Target{Name: "home", Config: path})

		err := step.Do(t.Context(), a)
		if err != nil {
			t.Fatalf("Do with the global home at %s: %v", tc.addr, err)
		}

		requireNames(t, "lines said with the global home at "+tc.addr, got.said, []string{tc.want})

		for file, content := range contents {
			data, err := os.ReadFile(file)
			if err != nil || string(data) != content {
				t.Fatalf("with the global home at %s the file %s is %q, %v, want it unchanged", tc.addr, file, data, err)
			}
		}
	}
}
