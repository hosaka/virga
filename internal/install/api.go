// Package install installs IncusOS on an environment's nodes and tells when they are ready.
package install

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"path"
	"time"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	"github.com/lxc/incus/v7/shared/api"
)

const (
	// Incus serves the IncusOS API under /os on this port.
	nodeAPIPort = 8443

	requestTimeout = 30 * time.Second
)

// nodeAPI is a client for a node's IncusOS API, reached through Incus on the node.
type nodeAPI struct {
	base   string
	client *http.Client
}

// newNodeAPI presents the environment's certificate. It doesn't verify the node's, which doesn't exist before first boot.
func newNodeAPI(address netip.Addr, certPEM, keyPEM []byte, wrap func(http.RoundTripper) http.RoundTripper) (*nodeAPI, error) {
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("the environment's client certificate: %w", err)
	}

	var transport http.RoundTripper = &http.Transport{
		TLSClientConfig: &tls.Config{
			Certificates:       []tls.Certificate{cert},
			InsecureSkipVerify: true,
			MinVersion:         tls.VersionTLS12,
		},
	}

	if wrap != nil {
		transport = wrap(transport)
	}

	return &nodeAPI{
		base:   "https://" + netip.AddrPortFrom(address, nodeAPIPort).String() + "/os",
		client: &http.Client{Transport: transport, Timeout: requestTimeout},
	}, nil
}

// system reads environment.os_version and environment.system_is_ready from GET /1.0.
func (a *nodeAPI) system(ctx context.Context) (string, bool, error) {
	var root struct {
		Environment struct {
			OSVersion     string `json:"os_version"`
			SystemIsReady bool   `json:"system_is_ready"`
		} `json:"environment"`
	}

	err := a.do(ctx, http.MethodGet, "/1.0", nil, &root)
	if err != nil {
		return "", false, err
	}

	return root.Environment.OSVersion, root.Environment.SystemIsReady, nil
}

// applications maps each installed application to its version.
func (a *nodeAPI) applications(ctx context.Context) (map[string]string, error) {
	var urls []string

	err := a.do(ctx, http.MethodGet, "/1.0/applications", nil, &urls)
	if err != nil {
		return nil, err
	}

	versions := map[string]string{}

	for _, u := range urls {
		name := path.Base(u)

		var app osapi.Application

		err := a.do(ctx, http.MethodGet, "/1.0/applications/"+name, nil, &app)
		if err != nil {
			return nil, err
		}

		versions[name] = app.State.Version
	}

	return versions, nil
}

func (a *nodeAPI) fallback(ctx context.Context) (osapi.SystemFallbackListener, error) {
	var f osapi.SystemFallbackListener

	err := a.do(ctx, http.MethodGet, "/1.0/system/fallback-listener", nil, &f)

	return f, err
}

// fixFallbackPort sets the fallback listener's address, sending its whole configuration back since a PUT replaces it.
func (a *nodeAPI) fixFallbackPort(ctx context.Context, listen string) error {
	f, err := a.fallback(ctx)
	if err != nil {
		return err
	}

	if f.Config.ListenAddress == listen {
		return nil
	}

	f.Config.ListenAddress = listen

	return a.do(ctx, http.MethodPut, "/1.0/system/fallback-listener", osapi.SystemFallbackListener{Config: f.Config}, nil)
}

// offer points the node's images provider at serverURL and moves it to channel, sending each document back whole since a PUT replaces it.
func (a *nodeAPI) offer(ctx context.Context, serverURL, channel string) error {
	var provider osapi.SystemProvider

	err := a.do(ctx, http.MethodGet, "/1.0/system/provider", nil, &provider)
	if err != nil {
		return err
	}

	if provider.Config.Config == nil {
		provider.Config.Config = map[string]string{}
	}

	provider.Config.Config["server_url"] = serverURL

	err = a.do(ctx, http.MethodPut, "/1.0/system/provider", osapi.SystemProvider{Config: provider.Config}, nil)
	if err != nil {
		return err
	}

	var update osapi.SystemUpdate

	err = a.do(ctx, http.MethodGet, "/1.0/system/update", nil, &update)
	if err != nil {
		return err
	}

	update.Config.Channel = channel

	return a.do(ctx, http.MethodPut, "/1.0/system/update", osapi.SystemUpdate{Config: update.Config}, nil)
}

// do sends a request and decodes the metadata of Incus's response envelope into out.
func (a *nodeAPI) do(ctx context.Context, method, endpoint string, body, out any) error {
	var payload io.Reader

	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}

		payload = bytes.NewReader(data)
	}

	req, err := http.NewRequestWithContext(ctx, method, a.base+endpoint, payload)
	if err != nil {
		return err
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}

	defer resp.Body.Close()

	var envelope api.Response

	err = json.NewDecoder(resp.Body).Decode(&envelope)
	if err != nil && resp.StatusCode == http.StatusOK {
		return fmt.Errorf("%s %s: %w", method, endpoint, err)
	}

	if resp.StatusCode != http.StatusOK || envelope.Type == api.ErrorResponse {
		return fmt.Errorf("%s %s: %s %s", method, endpoint, resp.Status, envelope.Error)
	}

	if out == nil {
		return nil
	}

	err = json.Unmarshal(envelope.Metadata, out)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, endpoint, err)
	}

	return nil
}
