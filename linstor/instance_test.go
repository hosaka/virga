package linstor_test

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
)

// nic are the devices of an instance with a NIC alone.
var nic = map[string]map[string]string{"eth0": {"type": "nic", "network": "apps"}}

// running is an instance on node-1 that runs with address, as GET /1.0/instances?recursion=2 has it.
func running(project, name, address string) api.InstanceFull {
	return api.InstanceFull{
		Instance: api.Instance{Project: project, Name: name, Location: "node-1", Status: "Running", ExpandedDevices: nic},
		State: &api.InstanceState{Network: map[string]api.InstanceStateNetwork{
			"lo":   {Addresses: []api.InstanceStateNetworkAddress{{Address: "127.0.0.1", Scope: "local"}}},
			"eth0": {Addresses: []api.InstanceStateNetworkAddress{{Address: address, Scope: "global"}}},
		}},
	}
}

// with has node list instances, and c have them as the cluster module read them.
func with(node *fake.Node, c *model.Cluster, instances ...api.InstanceFull) *model.Cluster {
	node.Handle("/1.0/instances", instances)

	var read []cluster.Instance
	for _, i := range instances {
		read = append(read, cluster.Instance{Project: i.Project, Name: i.Name, Member: i.Location, Status: i.Status})
	}

	cluster.From(c).Instances = read

	return c
}

// searches are the requests for instances that node saw.
func searches(node *fake.Node) []string {
	return slices.DeleteFunc(node.Requests(), func(r string) bool { return !strings.Contains(r, "/1.0/instances") })
}

func TestFindInstance(t *testing.T) {
	fake.Names(t)

	const other = "10.171.0.99"

	many := []api.InstanceFull{running("default", "linstor-controller", "127.0.0.1")}
	for i := range 39 {
		many = append(many, running("default", "app-"+strconv.Itoa(i), other))
	}

	stopped := api.InstanceFull{Instance: api.Instance{Project: "default", Name: "off", Location: "node-1", Status: "Stopped"}}
	lost := api.InstanceFull{Instance: api.Instance{Project: "team", Name: "lost", Location: "node-2", Status: "Error"}}

	for _, tc := range []struct {
		name      string
		host      string // the connection's, 127.0.0.1 when ""
		instances []api.InstanceFull
		want      string // project/instance, "" for none
		unread    string
	}{
		{"of 40 instances", "", many, "default/linstor-controller", ""},
		{"of another project", "", []api.InstanceFull{running("default", "app", other), running("infra", "ctl", "127.0.0.1")}, "infra/ctl", ""},
		{"of default and another", "", []api.InstanceFull{running("a", "x", "127.0.0.1"), running("default", "ctl", "127.0.0.1")}, "default/ctl", ""},
		{"of two others", "", []api.InstanceFull{running("a", "x", "127.0.0.1"), running("b", "y", "127.0.0.1")}, "", "several instances have the address 127.0.0.1: a/x and b/y"},
		{"by a host name", "linstor.test", []api.InstanceFull{running("default", "app", other), running("default", "ctl", "127.0.0.1")}, "default/ctl", ""},
		{"of none", "", []api.InstanceFull{running("default", "app", other), stopped}, "", ""},
		{"beside one on a lost member", "", []api.InstanceFull{running("default", "ctl", "127.0.0.1"), lost}, "default/ctl", ""},
		{"of none, one on a lost member", "", []api.InstanceFull{running("default", "app", other), lost, stopped}, "", "Incus gives no state of team/lost, which may have the controller's address"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nodes := threeNodes(t)
			connection := serveController(t, recorded(t, "app")).URL

			if tc.host != "" {
				connection = strings.Replace(connection, "127.0.0.1", tc.host, 1)
			}

			want := linstor.Controller{Connection: connection, Version: "1.35.3", InstanceUnread: tc.unread, InstanceSettled: tc.want == "" && tc.unread == ""}
			if tc.want != "" {
				want.Project, want.Instance, _ = strings.Cut(tc.want, "/")
				want.Member = "node-1"
			}

			got := observe(t, newTarget(t), with(nodes[0], formed(t, nodes, connection), tc.instances...)).Controller
			if got != want {
				t.Errorf("the controller is %+v, want %+v", got, want)
			}

			asked := searches(nodes[0])
			if len(asked) != 1 || !strings.HasPrefix(asked[0], "GET /1.0/instances?") || !strings.Contains(asked[0], "recursion=2") {
				t.Errorf("the requests for instances are %v, want one list with every state", asked)
			}
		})
	}
}

func TestFindInstanceAsksNothing(t *testing.T) {
	forget := fake.Names(t)
	forget()

	nodes := threeNodes(t)
	stopped := api.InstanceFull{Instance: api.Instance{Project: "default", Name: "off", Location: "node-1", Status: "Stopped"}}

	got := observe(t, newTarget(t), with(nodes[0], formed(t, nodes, "http://linstor.test:3370"), running("default", "ctl", "127.0.0.1"))).Controller
	if got.Instance != "" || !strings.Contains(got.InstanceUnread, "linstor.test") || !strings.Contains(got.InstanceUnread, "the name server is gone") {
		t.Errorf("with a name that doesn't resolve the controller is %+v, want why its instance isn't known", got)
	}

	connection := serveController(t, recorded(t, "app")).URL

	got = observe(t, newTarget(t), with(nodes[0], formed(t, nodes, connection), stopped)).Controller
	if got != (linstor.Controller{Connection: connection, Version: "1.35.3"}) {
		t.Errorf("with no instance that runs the controller is %+v, want it read and no instance", got)
	}

	c := formed(t, nodes, connection)
	cluster.From(c).Unread = "no answer"

	got = observe(t, newTarget(t), c).Controller
	if !strings.Contains(got.InstanceUnread, "no answer") {
		t.Errorf("with the instances unread the controller is %+v, want why its instance isn't known", got)
	}

	if len(searches(nodes[0])) != 0 {
		t.Errorf("the requests for instances are %v, want none", searches(nodes[0]))
	}
}

func TestFindInstanceThatIsKnown(t *testing.T) {
	nodes := threeNodes(t)
	connection := serveController(t, recorded(t, "app")).URL
	app, ctl := running("default", "app", "10.171.0.99"), running("infra", "ctl", "127.0.0.1")
	want := linstor.Controller{Connection: connection, Version: "1.35.3", Project: "infra", Instance: "ctl", Member: "node-1"}

	target := newTarget(t)

	// next is what the run's next observation has for the controller at connection, and wants asks requests for instances from it.
	next := func(connection string, asks int, instances ...api.InstanceFull) linstor.Controller {
		t.Helper()

		before := len(searches(nodes[0]))
		c := with(nodes[0], formed(t, nodes, connection), instances...)
		got := observe(t, target, c).Controller
		target.Earlier = c

		asked := searches(nodes[0])[before:]
		if len(asked) != asks {
			t.Errorf("the requests for instances are %v, want %d", asked, asks)
		}

		return got
	}

	got := next(connection, 1, app, ctl)
	if got != want {
		t.Fatalf("the controller is %+v, want %+v", got, want)
	}

	ctl.Location, want.Member = "node-2", "node-2"

	got = next(connection, 0, app, ctl)
	if got != want {
		t.Errorf("on another member the controller is %+v, want %+v", got, want)
	}

	none := linstor.Controller{Connection: connection, Version: "1.35.3", InstanceSettled: true}

	for _, asks := range []int{1, 0, 0} {
		got = next(connection, asks, app)
		if got != none {
			t.Errorf("without its instance the controller is %+v, want %+v", got, none)
		}
	}

	// A record of v0.1.0 has no instance for one outside the project default, which was all it searched.
	linstor.From(target.Earlier).Controller.InstanceSettled = false
	cluster.From(target.Earlier).Instances = []cluster.Instance{{Project: "default", Name: "app", Status: "Running"}, {Project: "infra", Name: "ctl", Status: "Running"}}

	got = next(connection, 1, app, ctl)
	if got != want {
		t.Errorf("after an earlier model that settled nothing the controller is %+v, want %+v", got, want)
	}

	next(connection, 1, app)

	got = next(connection, 1, app, ctl)
	if got != want {
		t.Errorf("once its instance runs the controller is %+v, want %+v", got, want)
	}

	// An instance that starts has no address before its controller answers.
	starting := "http://" + fake.Refused(t)
	next(starting, 1, app)
	next(starting, 1, app)

	// Of several controllers another may answer now.
	several := connection + "," + starting
	next(several, 1, app)
	next(several, 1, app)
}

func TestFindInstanceAfterAnIncompleteAnswer(t *testing.T) {
	const unread = "Incus gives no state of infra/ctl, which may have the controller's address"

	app, ctl := running("default", "app", "10.171.0.99"), running("infra", "ctl", "127.0.0.1")

	// Its interface has no address but the one for itself alone.
	starting := running("infra", "ctl", "127.0.0.1")
	delete(starting.State.Network, "eth0")

	offline := starting
	offline.ExpandedDevices = nil

	stopped := api.InstanceFull{Instance: api.Instance{Project: "infra", Name: "ctl", Location: "node-1", Status: "Stopped", ExpandedDevices: nic}, State: &api.InstanceState{}}

	for _, tc := range []struct {
		name   string
		listed api.InstanceFull // as the cluster module read it before
		answer []api.InstanceFull
		unread string
		asks   int // the requests for instances of the run's next observation
	}{
		{"left out, as one that moves", ctl, []api.InstanceFull{app}, unread, 1},
		{"left out and listed as stopped", stopped, []api.InstanceFull{app}, "", 0},
		{"stopped meanwhile, and started again", ctl, []api.InstanceFull{app, stopped}, "", 1},
		{"without an address yet", starting, []api.InstanceFull{app, starting}, "", 1},
		{"without a NIC", offline, []api.InstanceFull{app, offline}, "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nodes := threeNodes(t)
			connection := serveController(t, recorded(t, "app")).URL
			target := newTarget(t)

			first := with(nodes[0], formed(t, nodes, connection), app, tc.listed)
			nodes[0].Handle("/1.0/instances", tc.answer)

			got := observe(t, target, first).Controller
			if got.Version != "1.35.3" || got.Instance != "" || got.InstanceUnread != tc.unread {
				t.Errorf("the controller is %+v, want no instance, unread %q", got, tc.unread)
			}

			before := len(searches(nodes[0]))
			target.Earlier = first
			next := with(nodes[0], formed(t, nodes, connection), app, tc.listed)
			nodes[0].Handle("/1.0/instances", []api.InstanceFull{app, ctl})

			got = observe(t, target, next).Controller

			asked := len(searches(nodes[0])) - before
			if asked != tc.asks || (got.Instance == "ctl") != (tc.asks == 1) {
				t.Errorf("the next observation has %+v after %d requests for instances, want %d", got, asked, tc.asks)
			}
		})
	}
}

func TestFindInstanceWithoutAnAnswer(t *testing.T) {
	nodes := threeNodes(t)
	connection := serveController(t, recorded(t, "app")).URL
	target := newTarget(t)

	for range 2 {
		c := with(nodes[0], formed(t, nodes, connection), running("default", "ctl", "127.0.0.1"))
		nodes[0].HandleFunc("/1.0/instances", func(*http.Request) (int, any) { return http.StatusInternalServerError, "boom" })

		got := observe(t, target, c).Controller
		if got.Version != "1.35.3" || got.Instance != "" || !strings.Contains(got.InstanceUnread, "boom") {
			t.Errorf("the controller is %+v, want its version read and why its instance isn't known", got)
		}

		target.Earlier = c
	}

	if len(searches(nodes[0])) != 2 {
		t.Errorf("the requests for instances are %v, want one for each observation", searches(nodes[0]))
	}
}

func TestFindInstanceOfTheControllerThatAnswers(t *testing.T) {
	nodes := threeNodes(t)
	_, port, _ := strings.Cut(fake.Refused(t), ":")
	connection := "http://127.0.0.2:" + port + "," + serveController(t, recorded(t, "app")).URL

	got := observe(t, newTarget(t), with(nodes[0], formed(t, nodes, connection), running("default", "first", "127.0.0.2"), running("default", "second", "127.0.0.1"))).Controller
	if got.Instance != "second" {
		t.Errorf("the controller is %+v, want the instance of the second, which answers", got)
	}
}
