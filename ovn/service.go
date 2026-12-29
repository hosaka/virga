package ovn

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

// The fields of a node's OVN service that say whether it is on and with which southbound database.
const (
	enabledField  = "enabled"
	databaseField = "database"
)

// settings are what a step changes in the config of a node's OVN service beside switching it on.
type settings struct {
	fields map[string]any // the database among them
	says   string         // what the run says as it sends them, with no value but the database
	works  bool           // whether the node was a chassis as the plan was made, so a service that is on with the database needs nothing
}

// ServiceEntries adds a step to the plan p for each member of the model c. The
// step switches on the OVN service of the member and gives it OVN's southbound
// database, with a PUT request on the IncusOS API of the member. The member
// then becomes a chassis. Call ServiceEntries in the plan of an operation of
// your own that brings OVN up, after the entries that make the centrals:
//
//	ovn.ServiceEntries(p, c, southboundOf)
//
// southbound returns the connection to the southbound database, such as
// "tcp:10.0.0.101:6642,tcp:10.0.0.102:6642". Virga calls it when the first of
// the steps runs and not when it makes the plan, so southbound can read what an
// earlier step made. The later steps use the same answer. If southbound returns
// an error or "", the step fails and sends nothing.
//
// A step sends nothing to a member that works already. That is a member that
// was a chassis in c, by [ChassisOn], and whose service is on with the same
// database. When virga operation resume goes on with the operation, a step that
// began in an earlier run sends the configuration in each case. The request
// keeps every other field of the service's configuration as the member has it.
//
// If IncusOS answers the PUT request with an error, the error of the step has
// the status of the answer and not its text, because the text can have the TLS
// key of the service.
//
// ServiceEntries adds no step when c has no list of the members, so give the
// plan a gate that fails on such a model, such as [cluster.Healthy]. It adds no
// wait either. To wait until the members are chassis, add [ChassisComplete] as
// a wait or as a postcondition.
func ServiceEntries(p *plan.Plan, c *model.Cluster, southbound func(ctx context.Context, a *plan.Action) (string, error)) {
	database := "" // until a step has asked for it

	given := func(node string) func(ctx context.Context, a *plan.Action) (settings, error) {
		return func(ctx context.Context, a *plan.Action) (settings, error) {
			if database == "" {
				var err error

				database, err = southbound(ctx, a)
				if err != nil {
					return settings{}, err
				}
			}

			if database == "" {
				return settings{}, fmt.Errorf("OVN's southbound database has no address yet, so %s's OVN service stays as it is", node)
			}

			return settings{
				fields: map[string]any{databaseField: database},
				says:   "switching it on with the southbound database " + database,
				works:  ChassisOn(node)(c) == nil,
			}, nil
		}
	}

	members, _ := c.MemberNames() // none when they weren't read
	for _, member := range members {
		p.Step(enableStep(p, c, member, "OVN's southbound database", given(member)))
	}
}

// enableStep switches node's OVN service on, with what given gives once the step runs. with is what the step's text says of that.
func enableStep(p *plan.Plan, c *model.Cluster, node, with string, given func(ctx context.Context, a *plan.Action) (settings, error)) plan.Step {
	name := fmt.Sprintf("enable %s's OVN service", node)

	// IncusOS keeps the config of a PUT that then fails, so the service can be on and not run.
	begun := p.Began(name)

	return plan.Step{
		Name:  name,
		Say:   fmt.Sprintf("switch on %s's OVN service with %s, with PUT %s on its IncusOS API", node, with, servicePath),
		Again: true,
		Do: func(ctx context.Context, a *plan.Action) error {
			set, err := given(ctx, a)
			if err != nil {
				return plan.Unsent(err)
			}

			client, config, err := serviceConfig(ctx, a, c, node)
			if err != nil {
				return plan.Unsent(err)
			}

			// IncusOS answers any PUT that has the service on by restarting ovn-controller.
			if set.works && !begun && isOn(config) && config[databaseField] == set.fields[databaseField] {
				return nil
			}

			maps.Copy(config, set.fields)
			config[enabledField] = true

			a.Say(set.says)

			return putService(ctx, client, c, node, config)
		},
	}
}

// serviceConfig is a client for node's IncusOS API and the config of its OVN service, a map, so putService gives back every field the node has.
func serviceConfig(ctx context.Context, a *plan.Action, c *model.Cluster, node string) (*incusos.Client, map[string]any, error) {
	client, err := incusos.NodeClient(a.To(c, node), c, node)
	if err != nil {
		return nil, nil, err
	}

	var service struct {
		Config map[string]any `json:"config"`
	}

	err = client.Get(ctx, servicePath, &service)
	if err != nil {
		return nil, nil, err
	}

	if service.Config == nil {
		return nil, nil, errors.New("GET " + servicePath + " gives no config")
	}

	return client, service.Config, nil
}

// isOn reports whether the OVN service of config is on.
func isOn(config map[string]any) bool {
	on, ok := config[enabledField].(bool)

	return ok && on
}

// putService replaces the config of node's OVN service. An error the PUT was answered with is given by its status alone, since its text can have the config that was sent, with the client's key.
func putService(ctx context.Context, client *incusos.Client, c *model.Cluster, node string, config map[string]any) error {
	err := client.Do(ctx, http.MethodPut, servicePath, map[string]any{"config": config}, nil)
	put := fmt.Sprintf("PUT %s on %s's IncusOS API", servicePath, node)

	status, _, _ := strings.Cut(incusos.ErrorAnswer(err), " ")

	switch {
	case err == nil:
		return nil
	case status == "":
		return fmt.Errorf("%s: %w", put, err)
	}

	return fmt.Errorf("%s was answered with the status %s, and the answer's text is left out, since it can have the settings and their TLS key. A reboot of the node starts Open vSwitch, if that is what failed. %s sends the settings by hand and shows IncusOS's reason", put, status, editService(c, node))
}

// editService is the command that edits the config of node's OVN service. Incus passes a request on to a member of c alone.
func editService(c *model.Cluster, node string) string {
	const edit = "incus admin os service edit <remote>:ovn"

	_, member := c.Members[node]
	if member {
		return edit + " --target " + node
	}

	return edit + " with a remote of " + node + "'s own"
}
