package linstor

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"

	golinstor "github.com/LINBIT/golinstor/client"
	"github.com/lxc/incus/v7/shared/util"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
)

// The server config keys of the controllers Incus uses and of its TLS connection to one on https.
const (
	connectionKey = "storage.linstor.controller_connection"
	caCertKey     = "storage.linstor.ca_cert"
	clientCertKey = "storage.linstor.client_cert"
	clientKeyKey  = "storage.linstor.client_key"
)

// controllerPort is the port of the controller's REST API.
const controllerPort = "3370"

// controllerClient reaches one LINSTOR controller's REST API.
type controllerClient struct {
	*golinstor.Client

	http *http.Client
}

// connectionOf is the connection of c's Incus to its controllers, "" when it uses none and when no member of the cluster answered.
func connectionOf(c *model.Cluster) string {
	if c.Server == nil {
		return ""
	}

	return c.Server.Config[connectionKey]
}

// newControllerClient is a client for the first controller of c's connection that answers, or for its only one without asking it first. An error is final when the configuration has to change.
func newControllerClient(ctx context.Context, t *module.Target, c *model.Cluster) (*controllerClient, error) {
	urls, err := controllerURLs(connectionOf(c))
	if err != nil {
		return nil, plan.Final(err)
	}

	var keys map[string]string

	if slices.ContainsFunc(urls, func(u *url.URL) bool { return u.Scheme == "https" }) {
		keys, err = readKeys(ctx, t, c)
		if err != nil {
			return nil, fmt.Errorf("the certificates for the LINSTOR controller weren't read: %w", err)
		}
	}

	config, err := controllerTLS(keys, t.Insecure)
	if err != nil {
		return nil, plan.Final(err)
	}

	var clients []*controllerClient

	over := t.HTTPClientOver(config)

	for _, u := range urls {
		client, err := clientAt(u, over)
		if err != nil {
			return nil, plan.Final(err)
		}

		clients = append(clients, client)
	}

	if len(clients) == 1 {
		return clients[0], nil
	}

	return firstToAnswer(ctx, clients)
}

// clientAt is a client for the controller at u alone, so golinstor never looks for another. It takes no credentials, certificate, address or logger from the shell's LS_* variables, but fails when one names a file that can't be read.
func clientAt(u *url.URL, over *http.Client) (*controllerClient, error) {
	c, err := golinstor.NewClient(
		golinstor.BaseURL(u),
		golinstor.HTTPClient(over),
		golinstor.BasicAuth(&golinstor.BasicAuthCfg{}),
		golinstor.BearerToken(""),
		golinstor.Log(nil),
	)
	if err != nil {
		return nil, fmt.Errorf("the LINSTOR client: %w", err)
	}

	return &controllerClient{Client: c, http: over}, nil
}

// firstToAnswer asks every controller of clients for its version at once, within DialTimeout, and is the first in their order that gives it.
func firstToAnswer(ctx context.Context, clients []*controllerClient) (*controllerClient, error) {
	var wg sync.WaitGroup
	defer wg.Wait()

	ctx, cancel := context.WithTimeout(ctx, module.DialTimeout)
	defer cancel()

	answers := make([]chan error, len(clients))

	for i, client := range clients {
		answers[i] = make(chan error, 1)

		wg.Go(func() {
			_, err := client.Controller.GetVersion(ctx)
			answers[i] <- err
		})
	}

	var reasons []error

	for i, client := range clients {
		err := <-answers[i]
		if err == nil {
			return client, nil
		}

		reasons = append(reasons, fmt.Errorf("%s: %w", client.BaseURL().Host, err))
	}

	return nil, fmt.Errorf("no LINSTOR controller answers within %s: %w", module.DialTimeout, report(reasons))
}

// readKeys is the cluster's config as Incus shows it to this client, an admin's with the controller's client key. So it goes to controllerTLS and nowhere else.
func readKeys(ctx context.Context, t *module.Target, c *model.Cluster) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	srv, err := t.Cluster(ctx, c)
	if err != nil {
		return nil, err
	}

	server, _, err := srv.GetServer()
	if err != nil {
		return nil, err
	}

	return server.Config, nil
}

// controllerTLS is the TLS configuration Incus makes of keys for its controllers: the CA in it is the only root, and the system's are without one. An insecure one without a CA verifies nothing.
func controllerTLS(keys map[string]string, insecure bool) (*tls.Config, error) {
	ca, cert, key := keys[caCertKey], keys[clientCertKey], keys[clientKeyKey]
	config := &tls.Config{InsecureSkipVerify: insecure && ca == ""}

	if ca != "" {
		config.RootCAs = x509.NewCertPool()

		if !config.RootCAs.AppendCertsFromPEM([]byte(ca)) {
			return nil, errors.New(caCertKey + " has no certificate in PEM")
		}
	}

	switch {
	case cert == "":
		return config, nil
	case key == "":
		return nil, errors.New(clientKeyKey + " isn't set or isn't shown to this client")
	}

	pair, err := tls.X509KeyPair([]byte(cert), []byte(key))
	if err != nil {
		// The reason is left out, since it can quote the key.
		return nil, fmt.Errorf("%s and %s aren't a certificate and its key in PEM", clientCertKey, clientKeyKey)
	}

	config.Certificates = []tls.Certificate{pair}

	return config, nil
}

// controllerURLs are the controllers connection lists, by the defaults Incus has for it: http and controllerPort.
func controllerURLs(connection string) ([]*url.URL, error) {
	var urls []*url.URL

	for _, address := range util.SplitNTrimSpace(connection, ",", -1, true) {
		// In a URL an IPv6 address is in brackets.
		ip, err := netip.ParseAddr(address)
		if err == nil && ip.Is6() {
			address = "[" + address + "]"
		}

		if !strings.Contains(address, "://") {
			address = "http://" + address
		}

		u, err := url.Parse(address)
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
