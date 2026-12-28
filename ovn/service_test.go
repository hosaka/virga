package ovn_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"sync"
	"testing"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/ovn"
	"hosaka.cc/virga/plan"
)

const (
	// clientKey is the key of a member's OVN service, which nothing Virga prints or keeps may have.
	clientKey = "PRIVATE-OVN"

	// servicePath is the OVN service as a fake node serves it.
	servicePath = "/os/1.0/services/ovn"
)

// config is the config of a node's OVN service.
type config map[string]any

// changed is c with the fields of others over its own.
func (c config) changed(others config) config {
	all := maps.Clone(c)
	maps.Copy(all, others)

	return all
}

// switchedOff is the config of a service that is off, with a field that Virga's copy of the API doesn't know.
var switchedOff = config{"enabled": false, "database": "", "tunnel_address": "", "tunnel_protocol": "", "added_later": map[string]any{"list": []any{"a", 1.5}}}

// service is the OVN service of a fake node. As in IncusOS a PUT replaces the config first, also one that then fails.
type service struct {
	node *fake.Node

	mu     sync.Mutex
	config config
	fails  func(body string) (status int, answer any) // what a PUT with body fails with, nil for one that works
}

// serve has node serve its OVN service with c.
func serve(node *fake.Node, c config) *service {
	s := &service{node: node, config: c}

	node.HandleFunc(servicePath, func(r *http.Request) (int, any) {
		s.mu.Lock()
		defer s.mu.Unlock()

		if r.Method != http.MethodPut {
			return http.StatusOK, map[string]any{"state": map[string]any{}, "config": s.config}
		}

		body, err := io.ReadAll(r.Body)
		if err != nil {
			return http.StatusBadRequest, err.Error()
		}

		var sent struct {
			Config config `json:"config"`
		}

		err = json.Unmarshal(body, &sent)
		if err != nil {
			return http.StatusBadRequest, err.Error()
		}

		s.config = sent.Config

		if s.fails != nil {
			return s.fails(string(body))
		}

		return http.StatusOK, nil
	})

	return s
}

// failing has every PUT fail with status and an error that has the body it was sent, 0 for none.
func (s *service) failing(status int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.fails = nil
	if status != 0 {
		s.fails = func(body string) (int, any) { return status, "can't do " + body }
	}
}

// requirePuts fails the test unless want are the configs that s was sent, in order.
func (s *service) requirePuts(t *testing.T, want ...config) {
	t.Helper()

	var got []config

	for _, body := range s.node.Bodies(servicePath) {
		var sent map[string]config

		err := json.Unmarshal([]byte(body), &sent)
		if err != nil || len(sent) != 1 {
			t.Fatalf("a PUT has the body %s, %v, want a config alone", body, err)
		}

		got = append(got, sent["config"])
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("the service was sent\n%v\nwant\n%v", got, want)
	}
}

// at is c with node-1, node-2 and so on at the addresses of nodes.
func at(c *model.Cluster, nodes ...*fake.Node) *model.Cluster {
	for i, n := range nodes {
		c.Nodes[fmt.Sprintf("node-%d", i+1)] = model.Node{Address: n.Addr()}
	}

	return c
}

// stepOf is p's step name.
func stepOf(t *testing.T, p *plan.Plan, name string) *plan.Step {
	t.Helper()

	i := slices.Index(entryNames(p), name)
	if i < 0 || p.Entries()[i].Step == nil {
		t.Fatalf("the plan has no step %s, it has %q", name, entryNames(p))
	}

	return p.Entries()[i].Step
}

// do carries out p's step name in a run whose newest model is newest, and is what it said and its error.
func do(t *testing.T, p *plan.Plan, name string, newest *model.Cluster) (said []string, err error) {
	t.Helper()

	target := newTarget(t)
	target.Earlier = newest

	err = stepOf(t, p, name).Do(t.Context(), &plan.Action{Target: target, Say: func(text string) { said = append(said, text) }})

	return said, err
}

// refusal is the error of a PUT to node's OVN service that was answered with 500, with what sends it by hand.
func refusal(node, byHand string) string {
	return "PUT /1.0/services/ovn on " + node + "'s IncusOS API was answered with the status 500, and the answer's text is left out, since it can have the settings and their TLS key. A reboot of the node starts Open vSwitch, if that is what failed. " + byHand + " sends the settings by hand and shows IncusOS's reason"
}

// requireText fails the test unless want is the text of err, "" for none.
func requireText(t *testing.T, err error, want string) {
	t.Helper()

	got := ""
	if err != nil {
		got = err.Error()
	}

	if got != want {
		t.Errorf("the error is\n%q\nwant\n%q", got, want)
	}
}

// source is the southbound database that a test's southbound gives, and how often it was asked.
type source struct {
	database string
	err      error
	asked    int
}

// entries are the steps of ServiceEntries on c, in a resume's plan once an earlier run began some and finished others.
func (s *source) entries(t *testing.T, c *model.Cluster, began, finished []string) *plan.Plan {
	t.Helper()

	p := plan.New(nil)
	p.SetResumed(len(began) > 0)
	p.SetBegan(began)

	done := map[string]bool{}
	for _, name := range finished {
		done[name] = true
	}

	p.SetFinished(done)

	ovn.ServiceEntries(p, c, func(context.Context, *plan.Action) (string, error) {
		s.asked++

		return s.database, s.err
	})

	err := p.Validate()
	if err != nil {
		t.Fatalf("the plan: %v", err)
	}

	return p
}

// enabling are the names of the steps that switch the service of each of nodes on.
func enabling(nodes ...string) []string {
	var names []string
	for _, node := range nodes {
		names = append(names, "enable "+node+"'s OVN service")
	}

	return names
}

func TestServiceEntries(t *testing.T) {
	const said = "switching it on with the southbound database " + database

	nodes := fake.NewCluster(t, 3)
	first := serve(nodes[0], switchedOff.changed(config{"database": database})) // switched off by hand
	second := serve(nodes[1], switchedOff.changed(config{"enabled": true, "database": database}))
	third := serve(nodes[2], switchedOff.changed(config{
		"enabled": true, "database": "tcp:10.171.2.50:6642", "ic_chassis": true, "tunnel_address": "10.171.2.13", "tunnel_protocol": "vxlan",
		"tls_client_certificate": "certificate", "tls_client_key": clientKey, "tls_ca_certificate": "ca",
	}))

	c := at(complete(), nodes...)
	from := &source{database: database}
	p := from.entries(t, c, nil, nil)

	requireNames(t, "entries", entryNames(p), enabling("node-1", "node-2", "node-3"))

	if from.asked != 0 {
		t.Errorf("southbound was asked %d times by the plan, want none before a step runs", from.asked)
	}

	for i, name := range enabling("node-1", "node-2", "node-3") {
		want := fmt.Sprintf("switch on node-%d's OVN service with OVN's southbound database, with PUT /1.0/services/ovn on its IncusOS API", i+1)
		if stepOf(t, p, name).Say != want {
			t.Errorf("the step %s says %q, want %q", name, stepOf(t, p, name).Say, want)
		}

		got, err := do(t, p, name, c)
		requireText(t, err, "")

		if name == "enable node-2's OVN service" {
			requireNames(t, "lines of node-2, which is on with the database", got, nil)
		} else {
			requireNames(t, "lines of "+name, got, []string{said})
		}
	}

	on := config{"enabled": true, "database": database}
	requireAll := func() {
		first.requirePuts(t, switchedOff.changed(on))
		second.requirePuts(t)
		third.requirePuts(t, switchedOff.changed(config{
			"enabled": true, "database": database, "ic_chassis": true, "tunnel_address": "10.171.2.13", "tunnel_protocol": "vxlan",
			"tls_client_certificate": "certificate", "tls_client_key": clientKey, "tls_ca_certificate": "ca",
		}))
	}

	requireAll()

	if from.asked != 1 {
		t.Errorf("southbound was asked %d times by the three steps, want once", from.asked)
	}

	// A second run finds each on and a chassis.
	p = from.entries(t, c, nil, nil)
	for _, name := range entryNames(p) {
		_, err := do(t, p, name, c)
		requireText(t, err, "")
	}

	requireAll()
}

// IncusOS restarts a member's ovn-controller for a PUT, and has the settings of one that failed as if it had worked. So a member is left alone only when it is known to work.
func TestServiceEntriesLeaveAMemberThatWorks(t *testing.T) {
	const name = "enable node-1's OVN service"

	on := switchedOff.changed(config{"enabled": true, "database": database, "tls_client_key": clientKey})
	other := on.changed(config{"database": "tcp:10.171.2.50:6642"})

	for _, tc := range []struct {
		title           string
		has             config
		change          func(c *model.Cluster, s *ovn.State)
		began, finished []string
		sent            bool
	}{
		{"on and a chassis", on, asIs, nil, nil, false},
		{"on and no chassis", on, func(_ *model.Cluster, s *ovn.State) { s.Chassis = s.Chassis[1:] }, nil, nil, true},
		{"on and the chassis unread", on, func(_ *model.Cluster, s *ovn.State) { s.Chassis, s.ChassisUnread = nil, "no leader" }, nil, nil, true},
		{"on before the key is set", on, func(_ *model.Cluster, s *ovn.State) { *s = ovn.State{Nodes: s.Nodes} }, nil, nil, true},
		{"on with the centrals outside", on, moveOut, nil, nil, true},
		{"on with another database", other, asIs, nil, nil, true},
		{"off since the plan", on.changed(config{"enabled": false}), asIs, nil, nil, true},
		{"a resume after the step failed", on, asIs, []string{name}, nil, true},
		{"a resume after the step finished", on, asIs, []string{name}, []string{name}, true},
		{"a resume after another step", on, asIs, []string{"install OVN's centrals"}, nil, false},
	} {
		t.Run(tc.title, func(t *testing.T) {
			node := fake.NewNode(t)
			s := serve(node, tc.has)
			c := at(complete(), node)
			tc.change(c, ovn.From(c))

			said, err := do(t, (&source{database: database}).entries(t, c, tc.began, tc.finished), name, c)
			requireText(t, err, "")

			if !tc.sent {
				requireNames(t, "lines of the step", said, nil)
				s.requirePuts(t)

				return
			}

			requireNames(t, "lines of the step", said, []string{"switching it on with the southbound database " + database})
			s.requirePuts(t, on)
		})
	}
}

func TestServiceEntriesWithoutADatabase(t *testing.T) {
	node := fake.NewNode(t)
	s := serve(node, switchedOff)

	for _, tc := range []struct {
		from *source
		want string
	}{
		{&source{}, "OVN's southbound database has no address yet, so node-1's OVN service stays as it is"},
		{&source{err: errors.New("no address in the outputs")}, "no address in the outputs"},
	} {
		c := at(complete(), node)
		_, err := do(t, tc.from.entries(t, c, nil, nil), "enable node-1's OVN service", c)
		requireText(t, err, tc.want)

		// So a resume doesn't take the service for one that was sent something.
		if !plan.IsUnsent(err) {
			t.Errorf("the error %v isn't marked as of a step that changed nothing", err)
		}
	}

	s.requirePuts(t)
}

func TestServiceEntriesWithoutMembers(t *testing.T) {
	c := complete()
	c.Server, c.Members, c.MembersUnread = nil, map[string]model.Member{}, "no quorum"

	requireNames(t, "entries", entryNames((&source{database: database}).entries(t, c, nil, nil)), nil)
}

// IncusOS has the settings of a PUT that failed as if it had worked, so they don't tell a resume that the service runs.
func TestAServiceThatFailedIsSentItsSettingsAgain(t *testing.T) {
	const name = "enable node-1's OVN service"

	node := fake.NewNode(t)
	s := serve(node, switchedOff.changed(config{"tls_client_key": clientKey}))
	s.failing(http.StatusInternalServerError)

	c, from := at(complete(), node), &source{database: database}
	sent := switchedOff.changed(config{"enabled": true, "database": database, "tls_client_key": clientKey})

	_, err := do(t, from.entries(t, c, nil, nil), name, c)
	requireText(t, err, refusal("node-1", "incus admin os service edit <remote>:ovn --target node-1"))

	if plan.IsUnsent(err) {
		t.Errorf("the error %v is marked as of a step that changed nothing", err)
	}

	s.requirePuts(t, sent)
	s.failing(0)

	_, err = do(t, from.entries(t, c, []string{name}, nil), name, c)
	requireText(t, err, "")
	s.requirePuts(t, sent, sent)

	if !stepOf(t, from.entries(t, c, nil, nil), name).Again {
		t.Errorf("the step %s doesn't run again on a resume, want it to, since only it reads what the service has", name)
	}

	node.Stop()

	_, err = do(t, from.entries(t, c, nil, nil), name, c)
	if !plan.IsUnsent(err) {
		t.Errorf("the error of a node that doesn't answer is %v, want one of a step that changed nothing", err)
	}
}
