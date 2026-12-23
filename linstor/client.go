package linstor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"

	golinstor "github.com/LINBIT/golinstor/client"
	"github.com/lxc/incus/v7/shared/util"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// connectionKey is the server config key that names the controller Incus uses.
const connectionKey = "storage.linstor.controller_connection"

// controllerPort is the port of the controller's REST API.
const controllerPort = "3370"

// controllerClient reaches the LINSTOR controller's REST API.
type controllerClient struct {
	*golinstor.Client

	http *http.Client
}

// newControllerClient is a client for the controllers connection lists. It takes no credentials, certificate, address or logger from the shell's LS_* variables, but fails when one names a file that can't be read.
func newControllerClient(t *module.Target, connection string) (*controllerClient, error) {
	urls, err := controllerURLs(connection)
	if err != nil {
		return nil, err
	}

	// The controller is none of the cluster's servers, so it isn't shown the certificate they trust.
	bare := *t
	bare.ClientCertificate, bare.ClientKey = "", ""

	client, err := bare.HTTPClient()
	if err != nil {
		return nil, err
	}

	c, err := golinstor.NewClient(
		golinstor.BaseURL(urls...),
		golinstor.HTTPClient(client),
		golinstor.BasicAuth(&golinstor.BasicAuthCfg{}),
		golinstor.BearerToken(""),
		golinstor.Log(nil),
	)
	if err != nil {
		return nil, fmt.Errorf("the LINSTOR client: %w", err)
	}

	return &controllerClient{Client: c, http: client}, nil
}

// controllerURLs are the controllers connection lists, by the defaults Incus has for it: http and controllerPort.
func controllerURLs(connection string) ([]*url.URL, error) {
	var urls []*url.URL

	for _, address := range util.SplitNTrimSpace(connection, ",", -1, true) {
		u, err := url.Parse(address)
		if err != nil || u.Host == "" {
			u, err = url.Parse("http://" + address)
		}

		if err != nil {
			return nil, fmt.Errorf("%s: %w", connectionKey, err)
		}

		if u.Port() == "" {
			u.Host = net.JoinHostPort(u.Hostname(), controllerPort)
		}

		urls = append(urls, u)
	}

	if len(urls) == 0 {
		return nil, errors.New(connectionKey + " names no controller")
	}

	return urls, nil
}

// replicaView is a replica as GET /v1/view/resources has it, as far as the module reads it. golinstor's type lacks the replication states.
type replicaView struct {
	Name  string   `json:"name"`
	Node  string   `json:"node_name"`
	Flags []string `json:"flags"`
	State struct {
		InUse *bool `json:"in_use"`
	} `json:"state"`
	LayerObject struct {
		DRBD struct {
			Connections map[string]struct {
				Message string `json:"message"`
			} `json:"connections"` // by the peer's hostname
		} `json:"drbd"`
	} `json:"layer_object"`
	Volumes []struct {
		State struct {
			DiskState         string `json:"disk_state"`
			ReplicationStates map[string]struct {
				ReplicationState string `json:"replication_state"`
			} `json:"replication_states"` // by the peer's LINSTOR node name
		} `json:"state"`
	} `json:"volumes"`
}

// replicaViews are the replicas of every resource.
func (c *controllerClient) replicaViews(ctx context.Context) ([]replicaView, error) {
	u := c.BaseURL().ResolveReference(&url.URL{Path: "/v1/view/resources"})

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", u.Path, resp.Status)
	}

	var views []replicaView

	err = json.NewDecoder(resp.Body).Decode(&views)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", u.Path, err)
	}

	return views, nil
}

// osClient is a client for node's IncusOS API, by the routes the incusos module has for it.
func osClient(t *module.Target, c *model.Cluster, node string) (*incusos.Client, error) {
	e := incusos.Endpoint{Name: node, Address: c.Nodes[node].Address}

	_, member := c.Members[node]
	if member {
		for _, other := range slices.Sorted(maps.Keys(c.Members)) {
			status := c.Members[other].Status
			if other != node && (status == model.Online || status == model.Blocked) {
				e.Via = append(e.Via, c.Nodes[other].Address)
			}
		}
	}

	host, _, err := net.SplitHostPort(e.Address)
	_, port, portErr := net.SplitHostPort(incusos.From(c).Nodes[node].Fallback.Address)

	if err == nil && portErr == nil {
		e.Fallback = net.JoinHostPort(host, port)
	}

	return incusos.NewClient(t.To(c, node), e)
}
