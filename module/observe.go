package module

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/model"
)

// Observe builds the model: the core first, then each module's part after the parts it reads, given what it kept.
func Observe(ctx context.Context, t *Target, modules []Module) (*model.Cluster, error) {
	ordered, err := Order(modules)
	if err != nil {
		return nil, err
	}

	c, err := observeCore(ctx, t)
	if err != nil {
		return nil, err
	}

	var kept map[string]json.RawMessage

	if t.Keeper != nil {
		kept, err = t.Keeper.Load(ctx, t.Identity(c))
		if err != nil {
			return nil, fmt.Errorf("what the modules kept: %w", err)
		}
	}

	for _, m := range ordered {
		part, err := m.Observe(ctx, t, c, kept[m.Name()])
		if err != nil {
			return nil, fmt.Errorf("module %s: %w", m.Name(), err)
		}

		c.SetPart(m.Name(), part)
	}

	return c, nil
}

// Known is the core the target knows before anything is read: what it was given, and a real cluster's entries as nodes named by their address.
func (t *Target) Known() *model.Cluster {
	c := t.given()

	for _, entry := range t.Entries {
		address := hostPort(entry)
		c.Nodes[address] = model.Node{Address: address}
	}

	return c
}

// given is the core the target was given: its topology and an environment's nodes at their addresses.
func (t *Target) given() *model.Cluster {
	c := model.New()
	c.Topology = t.Topology

	for name, address := range t.Addresses {
		c.Nodes[name] = model.Node{Address: address}
	}

	return c
}

// observeCore reads the core from the first candidate that answers as a cluster member. A real cluster that answers at none of its entries has the earlier model's nodes, and fails before there is one.
func observeCore(ctx context.Context, t *Target) (*model.Cluster, error) {
	c := t.given()

	var (
		reasons       []error
		standalone    *api.Server // the first entry that answered unclustered
		standaloneURL string
	)

	for _, candidate := range t.candidates() {
		server, members, err := readCandidate(ctx, t, candidate)
		if err != nil {
			reasons = append(reasons, fmt.Errorf("%s: %w", candidate, err))

			continue
		}

		if server.Environment.ServerClustered {
			setCluster(c, candidate, server, members)

			return c, nil
		}

		if standalone == nil && slices.Contains(t.Entries, candidate) {
			standalone, standaloneURL = server, candidate
		}
	}

	if standalone != nil {
		c.Nodes[standalone.Environment.ServerName] = model.Node{Address: hostPort(standaloneURL)}

		return c, nil
	}

	switch {
	case len(t.Entries) > 0 && t.Earlier != nil:
		maps.Copy(c.Nodes, t.Earlier.Nodes)
	case len(t.Entries) > 0:
		return nil, fmt.Errorf("the remote %s answers at none of its addresses: %w", t.Name, errors.Join(reasons...))
	}

	return c, nil
}

// candidates are a real cluster's entries, then the environment's nodes by name.
func (t *Target) candidates() []string {
	urls := slices.Clone(t.Entries)

	for _, name := range slices.Sorted(maps.Keys(t.Addresses)) {
		urls = append(urls, "https://"+t.Addresses[name])
	}

	return urls
}

// readCandidate asks one candidate for GET /1.0, then for its members when it is clustered, all within RequestTimeout.
func readCandidate(ctx context.Context, t *Target, candidate string) (*api.Server, []api.ClusterMember, error) {
	ctx, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()

	srv, server, err := t.connect(ctx, candidate)
	if err != nil {
		return nil, nil, err
	}

	if !server.Environment.ServerClustered {
		return server, nil, nil
	}

	members, err := srv.GetClusterMembers()
	if err != nil {
		return nil, nil, err
	}

	return server, members, nil
}

// setCluster fills the core from the answers of the member at candidate. A member no node stands for becomes a node.
func setCluster(c *model.Cluster, candidate string, server *api.Server, members []api.ClusterMember) {
	c.Server = &model.Server{
		Version:     server.Environment.ServerVersion,
		Config:      map[string]string{},
		Address:     hostPort(candidate),
		Fingerprint: server.Environment.CertificateFingerprint,
	}

	for key, value := range server.Config {
		if !model.Secret(key) {
			c.Server.Config[key] = value
		}
	}

	for _, m := range members {
		address := hostPort(m.URL)

		c.Members[m.ServerName] = model.Member{
			Address:       address,
			Roles:         m.Roles,
			Status:        model.MemberStatus(m.Status),
			Message:       m.Message,
			Architecture:  m.Architecture,
			FailureDomain: m.FailureDomain,
			Groups:        m.Groups,
		}

		_, ok := c.Nodes[m.ServerName]
		if !ok {
			c.Nodes[m.ServerName] = model.Node{Address: address}
		}
	}
}

// hostPort is the host and port of a URL, "" when it doesn't parse.
func hostPort(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}

	return u.Host
}
