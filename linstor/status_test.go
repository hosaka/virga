package linstor_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/statustest"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// coming is the satellite that the offered release has in the tests of the status.
const coming = "1.36.1"

// ownModules are the modules that a repository without one of its own loads.
var ownModules = []module.Module{incusos.Module{}, cluster.Module{}, linstor.Module{}}

// upgraderNamed is a module that upgrades the controller, under a name of its own.
type upgraderNamed struct {
	upgrader

	name string
}

func (u upgraderNamed) Name() string { return u.name }

// reported is what the status of the module says of c with ownModules and others loaded.
func reported(c *model.Cluster, others ...module.Module) module.Report {
	return module.ReportOf(linstor.Module{}.Status(), c, slices.Concat(ownModules, others))
}

// requireTexts fails the test unless the lines of c's status with label have the texts want.
func requireTexts(t *testing.T, name string, r module.Report, label string, want ...string) {
	t.Helper()

	got := r.Text(label)
	if !slices.Equal(got, want) {
		t.Errorf("%s: the lines %s are\n%q\nwant\n%q", name, label, got, want)
	}
}

// cell is what the row of node has in the column header.
func cell(t *testing.T, r module.Report, node, header string) string {
	t.Helper()

	column := slices.Index(r.Header, header)
	row := slices.IndexFunc(r.Rows, func(row []string) bool { return row[0] == node })

	if column < 0 || row < 0 {
		t.Fatalf("the status has no column %s or no row of %s, it has %q and %q", header, node, r.Header, r.Rows)
	}

	return r.Rows[row][column]
}

// helpOf is the help of the status's column header.
func helpOf(t *testing.T, header string) string {
	t.Helper()

	columns := linstor.Module{}.Status().Columns

	i := slices.IndexFunc(columns, func(c module.Column) bool { return c.Header == header })
	if i < 0 {
		t.Fatalf("the status has no column %s", header)
	}

	return columns[i].Help
}

// runningAt is outdated with the controller and the satellites at version, but for node-2, which has the satellite staged and the status connection.
func runningAt(t *testing.T, version, staged, connection string) *model.Cluster {
	t.Helper()

	c := outdated(t)
	s := linstor.From(c)
	s.Controller.Version = version

	for name := range c.Members {
		setSatellite(c, name, version, before)
	}

	setSatellite(c, "node-2", staged, before)
	setConnection(s, "node-2", connection)

	return c
}

func TestStatusOnTheRecordedModel(t *testing.T) {
	c := carrying(offering(bootstrapped(t), later), coming, "")
	statustest.Golden(t, "testdata/status-linstor.txt", statustest.Draw(reported(c)))
}

func TestRuns(t *testing.T) {
	unlisted := runningAt(t, "1.35.3", "1.35.3", "ONLINE")
	delete(linstor.From(unlisted).Satellites, "node-2")

	unread := runningAt(t, "1.35.3", "1.35.3", "ONLINE")
	linstor.From(unread).Satellites, linstor.From(unread).Unread = nil, "no route"

	for name, tc := range map[string]struct {
		c    *model.Cluster
		want string
	}{
		"online":                                                    {runningAt(t, "1.35.3", "1.35.3", "ONLINE"), "1.35.3"},
		"online with a newer satellite staged":                      {runningAt(t, "1.35.3", coming, "ONLINE"), "1.35.3"},
		"online on a node that wasn't read":                         {runningAt(t, "1.35.3", "", "ONLINE"), "1.35.3"},
		"another version than the controller's, which is staged":    {runningAt(t, "1.35.3", coming, "VERSION_MISMATCH"), coming},
		"another version than the controller's, which isn't staged": {runningAt(t, coming, coming, "VERSION_MISMATCH"), "not " + coming},
		"another version, on a node that wasn't read":               {runningAt(t, coming, "", "VERSION_MISMATCH"), "-"},
		"offline":                            {runningAt(t, "1.35.3", "1.35.3", "OFFLINE"), "-"},
		"a node that LINSTOR doesn't list":   {unlisted, "-"},
		"lists that weren't read":            {unread, "-"},
		"a controller without a version":     {runningAt(t, "", "1.35.3", "ONLINE"), "-"},
		"a mismatch with an unknown version": {runningAt(t, "", "1.35.3", "VERSION_MISMATCH"), "-"},
	} {
		got := cell(t, reported(tc.c), "node-2", "RUNS")
		if got != tc.want {
			t.Errorf("%s: RUNS is %q, want %q", name, got, tc.want)
		}
	}
}

func TestColumnsOfANodeWithoutASatellite(t *testing.T) {
	c := outdated(t)
	s := linstor.From(c)
	s.Nodes["node-3"] = linstor.Node{Pinned: true, Unread: "refused"}
	setConnection(s, "node-3", "OFFLINE")

	r := reported(c)

	for _, tc := range []struct{ node, header, want string }{
		{"node-1", "SATELLITE", "1.35.3"},
		{"node-1", "PINNED", "yes"},
		{"node-1", "CONNECTION", "ONLINE"},
		{"node-1", "STORAGE", "linstor"},
		{"node-3", "SATELLITE", "-"},
		{"node-3", "PINNED", "-"},
		{"node-3", "CONNECTION", "OFFLINE"},
		{"node-3", "STORAGE", "-"},
	} {
		got := cell(t, r, tc.node, tc.header)
		if got != tc.want {
			t.Errorf("%s of %s is %q, want %q", tc.header, tc.node, got, tc.want)
		}
	}

	unpinned := s.Nodes["node-1"]
	unpinned.Pinned = false
	s.Nodes["node-1"] = unpinned
	s.Satellites["node-1"] = linstor.Satellite{Connection: "ONLINE", StoragePools: []string{"fast", "slow"}}

	r = reported(c)
	if cell(t, r, "node-1", "PINNED") != "no" || cell(t, r, "node-1", "STORAGE") != "fast, slow" {
		t.Errorf("the rows are %q, want node-1 without a pin and with two storage pools", r.Rows)
	}
}

func TestTheHelpOfRuns(t *testing.T) {
	const from = ". Virga works it out from the controller's version and the controller's connection to the satellite, and doesn't read it from the node"

	runs := helpOf(t, "RUNS")
	if !strings.HasSuffix(runs, from) {
		t.Errorf("the help of RUNS is %q, want it to end with %q", runs, from)
	}

	const lifts = "lifts the pin to stage the new satellite and sets it again"

	pinned := helpOf(t, "PINNED")
	if !strings.Contains(pinned, lifts) {
		t.Errorf("the help of PINNED is %q, want it to say that an update %s", pinned, lifts)
	}
}

func TestControllerLine(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(c *model.Cluster)
		want   string
	}{
		"an instance": {func(*model.Cluster) {}, "1.35.3, the instance linstor-controller of the project default on node-1"},
		"no known instance": {func(c *model.Cluster) {
			ctl := &linstor.From(c).Controller
			ctl.Project, ctl.Instance, ctl.Member = "", "", ""
		}, "1.35.3, at http://10.171.2.101:3370"},
		"no controller":                 {func(c *model.Cluster) { linstor.From(c).Controller = linstor.Controller{} }, "none, storage.linstor.controller_connection is unset"},
		"a controller that wasn't read": {func(c *model.Cluster) { silent(c) }, "not read: no route"},
		"a cluster that gave no answer": {func(c *model.Cluster) { *linstor.From(c), c.Server = linstor.State{}, nil }, "not read: no cluster is formed"},
		"a cluster that lists no members": {func(c *model.Cluster) {
			*linstor.From(c), c.Server, c.MembersUnread = linstor.State{}, nil, "no quorum"
		}, "not read: the cluster didn't list its members: no quorum"},
	} {
		c := outdated(t)
		tc.change(c)
		requireTexts(t, name, reported(c), "controller", tc.want)
	}
}

func TestRebootLines(t *testing.T) {
	both := runningAt(t, "1.35.3", coming, "ONLINE")
	setSatellite(both, "node-1", coming, before)

	for name, tc := range map[string]struct {
		c    *model.Cluster
		want []string
	}{
		"what runs is on the disk":     {outdated(t), nil},
		"a newer satellite staged":     {runningAt(t, "1.35.3", coming, "ONLINE"), []string{"node-2 runs 1.35.3 and has 1.36.1 on its disk, which its next reboot starts"}},
		"on two nodes":                 {both, []string{"node-1 runs 1.35.3 and has 1.36.1 on its disk, which its next reboot starts", "node-2 runs 1.35.3 and has 1.36.1 on its disk, which its next reboot starts"}},
		"another version that runs":    {runningAt(t, coming, coming, "VERSION_MISMATCH"), []string{"node-2 runs another satellite than the 1.36.1 on its disk, which its next reboot starts"}},
		"what was staged runs already": {runningAt(t, "1.35.3", coming, "VERSION_MISMATCH"), nil},
		"offline":                      {runningAt(t, "1.35.3", coming, "OFFLINE"), nil},
		"a node that wasn't read":      {runningAt(t, "1.35.3", "", "ONLINE"), nil},
	} {
		requireTexts(t, name, reported(tc.c), "reboot", tc.want...)
	}
}

func TestNextUpdate(t *testing.T) {
	// at is a cluster with the controller at version that the update brings coming to.
	at := func(version string) *model.Cluster {
		c := carrying(outdated(t), coming, "")
		linstor.From(c).Controller.Version = version

		return c
	}

	runsOffer := offering(outdated(t), before)
	noOffer := offering(outdated(t), "")
	incusos.From(noOffer).Offers[0].Unread = "connection refused"

	unreadMember := at("1.35.3")
	changeNode(unreadMember, "node-1", func(n *incusos.Node) { *n = incusos.Node{Unread: "no route"} })

	unreadIndex := allStaged(outdated(t), incusos.From(noOffer).Offers...)
	olderOffer := allStaged(outdated(t), incusos.From(runsOffer).Offers...)

	otherProvider := allStaged(outdated(t))
	for name := range otherProvider.Members {
		changeNode(otherProvider, name, func(n *incusos.Node) { n.Provider.Name = "operations-center" })
	}

	noChannel := allStaged(outdated(t), incusos.From(offering(outdated(t), "")).Offers...)
	incusos.From(noChannel).Offers[0].Channel = ""

	for name := range noChannel.Members {
		changeNode(noChannel, name, func(n *incusos.Node) { n.Update.Channel = "" })
	}

	noController := at("")
	linstor.From(noController).Controller = linstor.Controller{}

	const (
		brings  = "brings LINSTOR 1.36.1 with IncusOS " + target
		changes = brings + ". The controller is 1.35.3, and "
		unread  = "not known, the LINSTOR version of IncusOS " + target + " wasn't read"
	)

	for name, tc := range map[string]struct {
		c      *model.Cluster
		others []module.Module
		want   string
	}{
		"a newer version that a module follows": {at("1.35.3"), []module.Module{upgrader{}}, changes + "the module controller upgrades it"},
		"a newer version that two modules follow": {
			at("1.35.3"), []module.Module{upgraderNamed{name: "a"}, upgraderNamed{name: "b"}}, changes + "the modules a and b upgrade it",
		},
		"a newer version that no module follows": {
			at("1.35.3"), nil, changes + `no loaded module upgrades it. The update then stops before the first reboot, at its wait "LINSTOR's controller runs the staged version"`,
		},
		"a newer version with a member that wasn't read": {unreadMember, []module.Module{upgrader{}}, changes + "the module controller upgrades it"},
		"a newer version that every member staged": {
			readyToUpgrade(t), []module.Module{upgrader{}}, "brings LINSTOR 1.36.0 with IncusOS " + target + ". The controller is 1.35.3, and the module controller upgrades it",
		},
		"a newer version of a release that came out after the stage": {
			allStaged(outdated(t), incusos.From(carrying(offering(outdated(t), later), coming, "")).Offers...),
			[]module.Module{upgrader{}},
			"brings LINSTOR 1.36.1 with IncusOS " + later + ". The controller is 1.35.3, and the module controller upgrades it",
		},
		"the controller's version": {carrying(outdated(t), "1.35.3", ""), nil, "leaves LINSTOR at 1.35.3, which IncusOS " + target + " has too"},
		"an older version":         {at("1.37.0"), []module.Module{upgrader{}}, brings + ", older than the controller's 1.37.0. An update refuses that"},
		"a controller that wasn't read": {
			silent(at("1.35.3")), []module.Module{upgrader{}}, brings + ". The controller wasn't read",
		},
		"no controller":              {noController, []module.Module{upgrader{}}, brings + ". Incus uses no LINSTOR controller"},
		"no update":                  {runsOffer, nil, "none, every member runs IncusOS " + before + ", the newest that the images server offers"},
		"a release that isn't known": {noOffer, nil, "not known, the images server wasn't read"},
		"a version that wasn't read, with a reason":    {carrying(outdated(t), "", "404 Not Found"), nil, unread + ": 404 Not Found"},
		"a version that wasn't read, without a reason": {outdated(t), nil, unread},
		"an index that wasn't read":                    {unreadIndex, nil, unread + ": connection refused"},
		"a provider that doesn't say":                  {otherProvider, nil, unread},
		"members that follow no channel":               {noChannel, nil, unread},
		"a release that isn't offered": {
			olderOffer, nil, "not known, no member staged the satellite of IncusOS " + target + ", and the members' provider doesn't offer that release",
		},
	} {
		requireTexts(t, name, reported(tc.c, tc.others...), "next update", tc.want)
	}
}

func TestTheWaitInTheStatusIsThePlans(t *testing.T) {
	c := carrying(outdated(t), coming, "")

	_, ending, _ := strings.Cut(reported(c).Text("next update")[0], ` at its wait "`)

	wait, closed := strings.CutSuffix(ending, `"`)
	if !closed || wait != linstor.AfterUpgrade {
		t.Fatalf("the status names the wait %q, want %q", ending, linstor.AfterUpgrade)
	}

	entryOf(t, updating(t, c, incusos.UpdateArgs{}, nil, linstor.Module{}), wait)
}

func TestStatusWithoutTheSection(t *testing.T) {
	c, err := model.Load("../test/models/clustered.json", module.Codec(ownModules))
	if err != nil {
		t.Fatal(err)
	}

	s := &linstor.State{Nodes: map[string]linstor.Node{}}
	for name := range c.Nodes {
		s.Nodes[name] = linstor.Node{}
	}

	c.SetPart("linstor", s)

	r := reported(offering(c, later))

	want := [][]string{{"node-1", "-", "-", "-", "-", "-"}, {"node-2", "-", "-", "-", "-", "-"}, {"node-3", "-", "-", "-", "-", "-"}}
	if !slices.EqualFunc(r.Rows, want, slices.Equal) {
		t.Errorf("the rows are %q, want %q", r.Rows, want)
	}

	lines := []module.Line{
		{Label: "controller", Text: "none, storage.linstor.controller_connection is unset"},
		{Label: "next update", Text: "not known, the LINSTOR version of IncusOS " + later + " wasn't read"},
	}

	if !slices.Equal(r.Lines, lines) {
		t.Errorf("the lines are\n%q\nwant\n%q", r.Lines, lines)
	}
}

func TestStatusReadsTheOffers(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(server.Close)

	c := outdated(t)
	incusos.From(c).Offers = nil

	for name := range c.Members {
		changeNode(c, name, func(n *incusos.Node) { n.Provider.Config = map[string]string{"server_url": server.URL} })
	}

	err := linstor.Module{}.Status().Observe(t.Context(), newTarget(t), c)
	if err != nil {
		t.Fatalf("the status's Observe: %v", err)
	}

	offers := incusos.From(c).Offers
	if len(offers) != 1 || !strings.Contains(offers[0].Unread, "404") {
		t.Fatalf("the offers are %+v, want the one of the server, which wasn't read", offers)
	}
}
