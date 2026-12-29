package engine_test

import (
	"encoding/json"
	"maps"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/internal/layerkey"
	"hosaka.cc/virga/internal/substrate"
	"hosaka.cc/virga/topology"
)

// host is a fake virga remote with the environment lab, whose one machine node-1 is stopped and has no drive.
type host struct {
	*fake.Node

	mu        sync.Mutex
	keys      map[string]string            // the project's config
	profiles  map[string]map[string]string // each profile's config
	snapshots []string                     // the machine's
	restored  []string                     // the snapshots the machine was brought back to, in order
}

// hostOf is a host whose lab is of top at release and has the snapshot of each manifest, which it makes the virga remote of the test.
func hostOf(t *testing.T, top *topology.Topology, release string, manifests []layerkey.Manifest) (*host, *substrate.Host) {
	t.Helper()

	data, err := top.YAML()
	if err != nil {
		t.Fatalf("YAML: %v", err)
	}

	h := &host{Node: fake.NewNode(t), profiles: map[string]map[string]string{}, keys: map[string]string{
		substrate.OwnedKey: "true", "user.virga.schema": env.Schema, "user.virga.id": "1a2b3c4d", "user.virga.topology": string(data),
		"user.virga.release": release, "user.virga.subnet": "10.171.4.0/24", "user.virga.host": "{}",
	}}

	for _, m := range manifests {
		doc, err := json.Marshal(m)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}

		h.keys["user.virga.manifest."+m.Layer+"."+m.Key] = string(doc)
		h.snapshots = append(h.snapshots, env.SnapshotName(env.LayerRef{Name: m.Layer, Key: m.Key}))
	}

	s := api.Server{}
	s.APIExtensions, s.Auth = []string{"projects", "instances"}, "trusted"
	h.Handle("/1.0", s)
	h.HandleFunc("/1.0/projects/virga-lab", h.project)
	h.HandleFunc("/1.0/profiles", h.createProfile)
	h.HandleFunc("/1.0/profiles/virga-lock", h.profile)
	h.HandleFunc("/1.0/instances/node-1", h.machine)
	h.Handle("/1.0/instances/node-1/state", api.InstanceState{Status: "Stopped", StatusCode: api.Stopped})
	h.HandleFunc("/1.0/instances/node-1/snapshots", h.machineSnapshots)

	dir := t.TempDir()
	cert, key := fake.ClientCertificate(t)

	write(t, filepath.Join(dir, "client.crt"), cert)
	write(t, filepath.Join(dir, "client.key"), key)
	write(t, filepath.Join(dir, "servercerts", "virga.crt"), h.Certificate())
	write(t, filepath.Join(dir, "config.yml"), "remotes:\n  virga:\n    addr: "+h.URL()+"\n")
	t.Setenv("INCUS_CONF", dir)
	t.Setenv("INCUS_GLOBAL_CONF", t.TempDir())

	connected, err := substrate.Connect()
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}

	return h, connected
}

// project reads the project, or replaces its config, an empty value removing its key.
func (h *host) project(r *http.Request) (int, any) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if r.Method == http.MethodPut {
		var put api.ProjectPut

		_ = json.NewDecoder(r.Body).Decode(&put)
		maps.DeleteFunc(put.Config, func(_, value string) bool { return value == "" })
		h.keys = put.Config
	}

	return http.StatusOK, api.Project{Name: "virga-lab", ProjectPut: api.ProjectPut{Config: maps.Clone(h.keys)}}
}

func (h *host) createProfile(r *http.Request) (int, any) {
	h.mu.Lock()
	defer h.mu.Unlock()

	var post api.ProfilesPost

	_ = json.NewDecoder(r.Body).Decode(&post)

	if h.profiles[post.Name] != nil {
		return http.StatusBadRequest, "the profile exists"
	}

	h.profiles[post.Name] = post.Config

	return http.StatusOK, nil
}

func (h *host) profile(r *http.Request) (int, any) {
	h.mu.Lock()
	defer h.mu.Unlock()

	name := r.URL.Path[strings.LastIndexByte(r.URL.Path, '/')+1:]

	config, ok := h.profiles[name]
	if !ok {
		return http.StatusNotFound, "not found"
	}

	if r.Method == http.MethodDelete {
		delete(h.profiles, name)
	}

	return http.StatusOK, api.Profile{Name: name, ProfilePut: api.ProfilePut{Config: config}}
}

// machine reads the machine, or brings it back to a snapshot.
func (h *host) machine(r *http.Request) (int, any) {
	if r.Method != http.MethodPut {
		return http.StatusOK, api.Instance{Name: "node-1", Status: "Stopped"}
	}

	var put api.InstancePut

	_ = json.NewDecoder(r.Body).Decode(&put)

	h.mu.Lock()
	defer h.mu.Unlock()

	h.restored = append(h.restored, put.Restore)

	return ended("restore")
}

// ended answers with an operation that has ended already, so the client waits for no event.
func ended(id string) (int, any) {
	return http.StatusAccepted, api.Operation{ID: id, Class: api.OperationClassTask, Status: api.Success.String(), StatusCode: api.Success}
}

// machineSnapshots lists the machine's snapshots, or takes one.
func (h *host) machineSnapshots(r *http.Request) (int, any) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if r.Method == http.MethodPost {
		var post api.InstanceSnapshotsPost

		_ = json.NewDecoder(r.Body).Decode(&post)

		h.snapshots = append(h.snapshots, post.Name)

		return ended("snapshot")
	}

	urls := make([]string, 0, len(h.snapshots))
	for _, name := range h.snapshots {
		urls = append(urls, "/1.0/instances/node-1/snapshots/"+name)
	}

	return http.StatusOK, urls
}
