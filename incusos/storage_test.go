package incusos_test

import (
	"encoding/json"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	osapi "github.com/lxc/incus-os/incus-osd/api"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/topology"
)

// dataID is the id IncusOS reports for a virtual node's drive data.
var dataID = incusos.DriveID(true, topology.Drive{Name: "data"})

// dataPool is the reference pool, on node-1's drive data.
var dataPool = incusos.PoolSpec{Name: "data", Type: "zfs-raid0", Drives: []incusos.DriveSpec{{Name: "data", ID: dataID}}}

// installed is the model of one virtual node node-1, read and ready, with drives.
func installed(drives ...incusos.Drive) *model.Cluster {
	c := model.New()
	c.Nodes["node-1"] = model.Node{Address: "10.171.0.11:8443"}
	c.SetPart("incusos", &incusos.State{Virtual: true, Nodes: map[string]incusos.Node{
		"node-1": {Route: incusos.RouteDirect, Ready: true, Drives: drives},
	}})

	return c
}

// inPool is the model of node-1 with its drive data in pool data, which has volumes.
func inPool(volumes ...string) *model.Cluster {
	c := installed(incusos.Drive{ID: dataID, MemberPool: "data"})

	n := incusos.From(c).Nodes["node-1"]
	n.Pools = []incusos.Pool{{Name: "data", Type: "zfs-raid0", Drives: []string{dataID}, Volumes: volumes}}
	incusos.From(c).Nodes["node-1"] = n

	return c
}

// at is c with node-1 at node's address.
func at(c *model.Cluster, node *fake.Node) *model.Cluster {
	c.Nodes["node-1"] = model.Node{Address: node.Addr()}

	return c
}

// planned is the plan of node-1's pool data on c, wiping the drives wipe names.
func planned(c *model.Cluster, wipe ...string) *plan.Plan {
	p := plan.New(nil)
	incusos.StorageGates(p, c, "node-1", []incusos.PoolSpec{dataPool})
	incusos.StorageSteps(p, c, "node-1", []incusos.PoolSpec{dataPool}, wipe)

	return p
}

func stepNames(p *plan.Plan) []string {
	var names []string
	for _, e := range p.Entries() {
		names = append(names, e.Name())
	}

	return names
}

// stepOf is the step of p named name.
func stepOf(t *testing.T, p *plan.Plan, name string) *plan.Step {
	t.Helper()

	for _, e := range p.Entries() {
		if e.Step != nil && e.Step.Name == name {
			return e.Step
		}
	}

	t.Fatalf("the plan has no step %s, it has %v", name, stepNames(p))

	return nil
}

// acted is what a step's Do said and kept.
type acted struct {
	said   []string
	module string
	kept   any
}

// action is an action on target that records what the step said and kept in the returned acted.
func action(target *module.Target) (*plan.Action, *acted) {
	got := &acted{}

	return &plan.Action{
		Target: target,
		Say:    func(text string) { got.said = append(got.said, text) },
		Keep: func(owner string, doc any) error {
			got.module, got.kept = owner, doc

			return nil
		},
	}, got
}

// saidContains reports whether a line said contains text.
func (a *acted) saidContains(text string) bool {
	return slices.ContainsFunc(a.said, func(line string) bool { return strings.Contains(line, text) })
}

// storageWith is what GET /1.0/system/storage answers with the drive data in pool memberPool, "" for none.
func storageWith(memberPool string) osapi.SystemStorage {
	return osapi.SystemStorage{State: osapi.SystemStorageState{Drives: []osapi.SystemStorageDrive{{ID: dataID, MemberPool: memberPool}}}}
}

// sent is how many times node saw request, such as "POST /os/1.0/system/storage/:wipe-drive".
func sent(node *fake.Node, request string) int {
	count := 0

	for _, r := range node.Requests() {
		if r == request {
			count++
		}
	}

	return count
}

func TestDriveID(t *testing.T) {
	got := incusos.DriveID(true, topology.Drive{Name: "data"})
	if got != "/dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_incus_data" {
		t.Fatalf("a virtual drive data is %q", got)
	}

	got = incusos.DriveID(false, topology.Drive{Name: "data", ID: "nvme-abc"})
	if got != "/dev/disk/by-id/nvme-abc" {
		t.Fatalf("a real drive data of id nvme-abc is %q", got)
	}
}

func TestDriveRule(t *testing.T) {
	gate := func(c *model.Cluster) error {
		for _, g := range planned(c).Gates() {
			if g.Name == "drive node-1:data" {
				return g.Check(c)
			}
		}

		t.Fatalf("the plan has no gate drive node-1:data")

		return nil
	}

	cases := []struct {
		drives []incusos.Drive
		want   string // "" when the gate holds
	}{
		{[]incusos.Drive{{ID: dataID}}, ""},
		{[]incusos.Drive{{ID: dataID, MemberPool: "data"}}, ""},
		{[]incusos.Drive{{ID: dataID, Boot: true, MemberPool: "local"}}, "boots the node"},
		{[]incusos.Drive{{ID: dataID, MemberPool: "other"}}, "belongs to pool other"},
		{nil, dataID},
	}

	for _, tc := range cases {
		err := gate(installed(tc.drives...))
		if tc.want == "" && err != nil {
			t.Fatalf("the gate on %+v: %v, want it to hold", tc.drives, err)
		}

		if tc.want != "" {
			requireFails(t, err, tc.want)
		}
	}

	c := installed(incusos.Drive{ID: dataID})
	incusos.From(c).Nodes["node-1"] = incusos.Node{Unread: "connection refused"}
	requireFails(t, gate(c), "node-1 doesn't answer: connection refused")
}

func TestStorageSteps(t *testing.T) {
	poolAndVolume := []string{"create pool data on node-1", "create volume data/incus on node-1"}
	free := incusos.Drive{ID: dataID}

	cases := []struct {
		c    *model.Cluster
		wipe []string
		want []string
	}{
		{installed(free), nil, poolAndVolume},
		{installed(free), []string{"data"}, append([]string{"wipe node-1:data"}, poolAndVolume...)},
		{installed(free), []string{"other"}, poolAndVolume},
		{installed(incusos.Drive{ID: dataID, Boot: true, MemberPool: "local"}), []string{"data"}, poolAndVolume},
		{inPool(), []string{"data"}, poolAndVolume},
	}

	for i, tc := range cases {
		got := stepNames(planned(tc.c, tc.wipe...))
		if !slices.Equal(got, tc.want) {
			t.Fatalf("case %d: the steps with wipe %v are %v, want %v", i, tc.wipe, got, tc.want)
		}
	}

	p := planned(inPool(), "data")
	pool, volume := stepOf(t, p, "create pool data on node-1").Done, stepOf(t, p, "create volume data/incus on node-1").Done

	err := pool(inPool())
	if err != nil {
		t.Fatalf("the pool step's Done on a node with pool data: %v", err)
	}

	requireFails(t, pool(installed(free)), "node-1 has no pool data")
	requireFails(t, volume(inPool()), "node-1's pool data has no volume incus")

	err = volume(inPool("incus"))
	if err != nil {
		t.Fatalf("the volume step's Done on a pool with a volume incus: %v", err)
	}
}

func TestCreatePoolSendsTheConfigBack(t *testing.T) {
	target := newTarget(t, true)
	node := fake.NewNode(t)
	answerRoot(node)

	rule := osapi.SystemStorageDeviceRule{Match: osapi.SystemStorageDeviceRuleMatch{Transport: "nvme"}, Scheduler: "none"}

	var put osapi.SystemStorage

	node.HandleFunc("/os/1.0/system/storage", func(r *http.Request) (int, any) {
		if r.Method == http.MethodPut {
			err := json.NewDecoder(r.Body).Decode(&put)
			if err != nil {
				return http.StatusBadRequest, err
			}

			return http.StatusOK, nil
		}

		storage := storageWith("")
		storage.Config = osapi.SystemStorageConfig{
			ScrubSchedule: "0 4 * * 0",
			DeviceRules:   []osapi.SystemStorageDeviceRule{rule},
			Pools:         []osapi.SystemStoragePool{{Name: "local", Type: "zfs-raid0", Devices: []string{localPart}}},
		}

		return http.StatusOK, storage
	})

	earlier := incusos.KeptPool{Node: "node-2", Drive: "data", Pool: "data"}
	created := incusos.KeptPool{Node: "node-1", Drive: "data", Pool: "data"}

	c := at(installed(incusos.Drive{ID: dataID}), node)
	incusos.From(c).Kept = incusos.Kept{Pools: []incusos.KeptPool{earlier}}

	s := stepOf(t, planned(c), "create pool data on node-1")
	a, got := action(target)

	err := s.Do(t.Context(), a)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	pools := []osapi.SystemStoragePool{{Name: "data", Type: "zfs-raid0", Devices: []string{dataID}}}
	if put.Config.ScrubSchedule != "0 4 * * 0" || !reflect.DeepEqual(put.Config.DeviceRules, []osapi.SystemStorageDeviceRule{rule}) || !reflect.DeepEqual(put.Config.Pools, pools) {
		t.Fatalf("the PUT's config is %+v, want the node's own with pools %+v", put.Config, pools)
	}

	want := incusos.Kept{Pools: []incusos.KeptPool{earlier, created}}
	if got.module != "incusos" || !reflect.DeepEqual(got.kept, want) {
		t.Fatalf("Keep got (%q, %+v), want (incusos, %+v)", got.module, got.kept, want)
	}

	if !got.saidContains("pool_recovery_keys") {
		t.Fatalf("Do said %q, want where the pool's recovery key is", got.said)
	}

	// The run's last observation has what the plan's earlier steps kept.
	newest := installed()
	other := incusos.KeptPool{Node: "node-3", Drive: "data", Pool: "data"}
	incusos.From(newest).Kept = incusos.Kept{Pools: []incusos.KeptPool{earlier, other}}
	target.Earlier = newest

	a, got = action(target)

	err = s.Do(t.Context(), a)
	if err != nil {
		t.Fatalf("Do after an observation: %v", err)
	}

	want = incusos.Kept{Pools: []incusos.KeptPool{earlier, other, created}}
	if !reflect.DeepEqual(got.kept, want) {
		t.Fatalf("Keep after an observation got %+v, want %+v", got.kept, want)
	}
}

func TestCreatePoolKeepsWhatItDoesNotKnow(t *testing.T) {
	given := map[string]any{
		"future_field":   json.RawMessage(`{"a":1}`),
		"future_number":  json.RawMessage(`1.50`),
		"scrub_schedule": json.RawMessage(`"0 4 * * 0"`),
		"device_rules":   json.RawMessage(`[{"id":"x"}]`),
		"pools":          json.RawMessage(`[{"name":"local"}]`),
	}

	cases := []struct {
		storage map[string]any // what GET /1.0/system/storage answers
		want    map[string]any // the PUT's config besides its pools
	}{
		{map[string]any{"config": given}, given},
		{map[string]any{"config": nil}, nil},
		{map[string]any{}, nil},
	}

	for i, tc := range cases {
		node := fake.NewNode(t)
		answerRoot(node)

		var put struct {
			Config map[string]json.RawMessage `json:"config"`
		}

		node.HandleFunc("/os/1.0/system/storage", func(r *http.Request) (int, any) {
			if r.Method == http.MethodPut {
				err := json.NewDecoder(r.Body).Decode(&put)
				if err != nil {
					return http.StatusBadRequest, err.Error()
				}

				return http.StatusOK, nil
			}

			return http.StatusOK, tc.storage
		})

		a, _ := action(newTarget(t, true))

		err := stepOf(t, planned(at(installed(incusos.Drive{ID: dataID}), node)), "create pool data on node-1").Do(t.Context(), a)
		if err != nil {
			t.Fatalf("case %d: Do: %v", i, err)
		}

		var pools []osapi.SystemStoragePool

		err = json.Unmarshal(put.Config["pools"], &pools)

		want := []osapi.SystemStoragePool{{Name: "data", Type: "zfs-raid0", Devices: []string{dataID}}}
		if err != nil || !reflect.DeepEqual(pools, want) {
			t.Fatalf("case %d: the PUT's pools are %s, want %+v", i, put.Config["pools"], want)
		}

		delete(put.Config, "pools")

		kept := map[string]string{}
		for key, value := range put.Config {
			kept[key] = string(value)
		}

		wanted := map[string]string{}
		for key, value := range tc.want {
			if key != "pools" {
				wanted[key] = string(value.(json.RawMessage))
			}
		}

		if !maps.Equal(kept, wanted) {
			t.Fatalf("case %d: the PUT's config besides its pools is %v, want %v", i, kept, wanted)
		}
	}
}

func TestCreatePoolFailureOffersBothWaysOut(t *testing.T) {
	node := fake.NewNode(t)
	answerRoot(node)
	node.HandleFunc("/os/1.0/system/storage", func(r *http.Request) (int, any) {
		if r.Method == http.MethodPut {
			return http.StatusInternalServerError, "is part of potentially active pool"
		}

		return http.StatusOK, storageWith("")
	})

	c := at(installed(incusos.Drive{ID: dataID}), node)
	a, got := action(newTarget(t, true))

	err := stepOf(t, planned(c), "create pool data on node-1").Do(t.Context(), a)
	for _, text := range []string{"is part of potentially active pool", ":import-pool", "--wipe node-1:data"} {
		requireFails(t, err, text)
	}

	if !plan.IsFinal(err) || got.kept != nil {
		t.Fatalf("Do = %v and kept %+v, want it final and nothing kept", err, got.kept)
	}
}

func TestWipe(t *testing.T) {
	const wipe = "POST /os/1.0/system/storage/:wipe-drive"

	cases := []struct {
		storage int    // the status of GET /1.0/system/storage
		pool    string // the drive's member_pool there
		posts   int
		want    string // "" when Do returns nil
	}{
		{http.StatusOK, "", 1, ""},
		{http.StatusOK, "data", 0, ""},
		{http.StatusOK, "other", 1, "drive is in use"},
		{http.StatusInternalServerError, "", 0, "boom"},
	}

	for _, tc := range cases {
		node := fake.NewNode(t)
		answerRoot(node)
		node.HandleFunc("/os/1.0/system/storage", func(*http.Request) (int, any) {
			if tc.storage != http.StatusOK {
				return tc.storage, "boom"
			}

			return http.StatusOK, storageWith(tc.pool)
		})

		var body map[string]any

		node.HandleFunc("/os/1.0/system/storage/:wipe-drive", func(r *http.Request) (int, any) {
			_ = json.NewDecoder(r.Body).Decode(&body)
			if tc.pool == "other" {
				return http.StatusBadRequest, "drive is in use"
			}

			return http.StatusOK, nil
		})

		a, got := action(newTarget(t, true))

		err := stepOf(t, planned(at(installed(incusos.Drive{ID: dataID}), node), "data"), "wipe node-1:data").Do(t.Context(), a)
		if sent(node, wipe) != tc.posts {
			t.Fatalf("with the drive in pool %q the node saw %v, want %d wipes", tc.pool, node.Requests(), tc.posts)
		}

		if tc.want != "" {
			requireFails(t, err, tc.want)

			continue
		}

		if err != nil {
			t.Fatalf("with the drive in pool %q Do = %v, want nil", tc.pool, err)
		}

		if tc.pool == "data" && !got.saidContains("in pool data already, not wiped") {
			t.Fatalf("with the drive in pool data Do said %q, want that it wiped nothing", got.said)
		}

		if tc.posts == 1 && !reflect.DeepEqual(body, map[string]any{"id": dataID, "secure_wipe": false}) {
			t.Fatalf("the wipe's body is %v, want the drive's id and no secure wipe", body)
		}
	}
}

func TestWipeOutlastsTheRequestTimeout(t *testing.T) {
	shorten(t, 200*time.Millisecond, 200*time.Millisecond)

	node := fake.NewNode(t)
	answerRoot(node)
	node.Handle("/os/1.0/system/storage", storageWith(""))
	node.HandleFunc("/os/1.0/system/storage/:wipe-drive", func(*http.Request) (int, any) {
		time.Sleep(500 * time.Millisecond)

		return http.StatusOK, nil
	})

	s := stepOf(t, planned(at(installed(incusos.Drive{ID: dataID}), node), "data"), "wipe node-1:data")
	a, _ := action(newTarget(t, true))

	err := s.Do(t.Context(), a)
	if err != nil {
		t.Fatalf("Do of a wipe slower than a request's timeout = %v, want nil", err)
	}

	incusos.ShortenWipe(t, 100*time.Millisecond)

	err = s.Do(t.Context(), a)
	if err == nil || plan.IsFinal(err) {
		t.Fatalf("Do of a wipe slower than the wipe's timeout = %v, want an error that isn't final", err)
	}
}

func TestCreateVolume(t *testing.T) {
	for _, tc := range []struct {
		volume, use         string // the spec's
		wantVolume, wantUse string
	}{
		{"", "", "incus", "incus"},
		{"replicas", "linstor", "replicas", "linstor"},
	} {
		node := fake.NewNode(t)
		answerRoot(node)

		var body map[string]any

		node.HandleFunc("/os/1.0/system/storage/:create-volume", func(r *http.Request) (int, any) {
			_ = json.NewDecoder(r.Body).Decode(&body)

			return http.StatusOK, nil
		})

		pool := dataPool
		pool.Volume, pool.Use = tc.volume, tc.use

		p := plan.New(nil)
		incusos.StorageSteps(p, at(installed(incusos.Drive{ID: dataID}), node), "node-1", []incusos.PoolSpec{pool}, nil)
		step := stepOf(t, p, "create volume data/"+tc.wantVolume+" on node-1")
		a, _ := action(newTarget(t, true))

		err := step.Do(t.Context(), a)

		want := map[string]any{"pool": "data", "name": tc.wantVolume, "use": tc.wantUse}
		if err != nil || sent(node, "POST /os/1.0/system/storage/:create-volume") != 1 || !reflect.DeepEqual(body, want) {
			t.Fatalf("Do = %v, the node saw %v with the body %v, want one create-volume with %v", err, node.Requests(), body, want)
		}

		requireFails(t, step.Done(inPool("other")), "node-1's pool data has no volume "+tc.wantVolume)

		err = step.Done(inPool("other", tc.wantVolume))
		if err != nil {
			t.Fatalf("Done with the volume %s there: %v", tc.wantVolume, err)
		}
	}
}

func TestKeptDriveGetsANote(t *testing.T) {
	kept := incusos.Kept{Pools: []incusos.KeptPool{{Node: "node-1", Drive: "data", Pool: "data"}}}

	c := installed(incusos.Drive{ID: dataID})
	incusos.From(c).Kept = kept

	notes := planned(c).Notes()
	if len(notes) != 1 || !strings.Contains(notes[0], "node-1") || !strings.Contains(notes[0], "--wipe node-1:data") {
		t.Fatalf("the notes on a kept drive that looks free are %q, want one that names node-1 and --wipe node-1:data", notes)
	}

	c = installed(incusos.Drive{ID: dataID, MemberPool: "data"})
	incusos.From(c).Kept = kept

	notes = planned(c).Notes()
	if len(notes) != 0 {
		t.Fatalf("the notes on a kept drive in pool data are %q, want none", notes)
	}

	notes = planned(installed(incusos.Drive{ID: dataID})).Notes()
	if len(notes) != 0 {
		t.Fatalf("the notes with nothing kept are %q, want none", notes)
	}
}

func TestStorageStepsOfAVolumeInAPoolTheNodeHas(t *testing.T) {
	const (
		create = "create volume local/data on node-2"
		say    = "create the volume data for the use incus in node-2's pool local, "
		with   = "with POST /1.0/system/storage/:create-volume"
	)

	installed := recorded(t, "three-installed.json")
	data := incusos.PoolSpec{Name: "local", Volume: "data", Quota: 2147483648}

	planOf := func(c *model.Cluster, pools ...incusos.PoolSpec) *plan.Plan {
		p := plan.New(nil)
		incusos.StorageGates(p, c, "node-2", pools)
		incusos.StorageSteps(p, c, "node-2", pools, []string{"data"})

		return p
	}

	p := planOf(installed, data)
	requireNames(t, "steps", stepNames(p), []string{create})

	gate := onlyGate(t, p)
	if p.Gates()[0].Name != "pool node-2:local" {
		t.Fatalf("the gate is %q, want pool node-2:local", p.Gates()[0].Name)
	}

	requireGatesHold(t, p, installed)

	other := data
	other.Volume = "other"
	onlyGate(t, planOf(installed, data, other))

	for _, tc := range []struct {
		quota int64
		want  string // the quota as the step says it, "" for no clause
	}{
		{0, ""},
		{2147483648, "2GiB"},
		{1610612736, "1536MiB"},
		{20000000000, "19531250KiB"},
		{2147483649, "2147483649B"},
	} {
		pool := data
		pool.Quota = tc.quota

		want := say + with
		if tc.want != "" {
			want = say + "with a quota of " + tc.want + ", " + with
		}

		got := stepOf(t, planOf(installed, pool), create).Say
		if got != want {
			t.Fatalf("with the quota %d the step says %q, want %q", tc.quota, got, want)
		}
	}

	for _, tc := range []struct {
		quota int64
		want  map[string]any
	}{
		{2147483648, map[string]any{"pool": "local", "name": "data", "use": "incus", "quota": float64(2147483648)}},
		{0, map[string]any{"pool": "local", "name": "data", "use": "incus"}},
	} {
		node := fake.NewNode(t)
		answerRoot(node)

		var body map[string]any

		node.HandleFunc("/os/1.0/system/storage/:create-volume", func(r *http.Request) (int, any) {
			_ = json.NewDecoder(r.Body).Decode(&body)

			return http.StatusOK, nil
		})

		c := recorded(t, "three-installed.json")
		c.Nodes["node-2"] = model.Node{Address: node.Addr()}

		pool := data
		pool.Quota = tc.quota

		a, _ := action(newTarget(t, true))

		err := stepOf(t, planOf(c, pool), create).Do(t.Context(), a)
		if err != nil || !reflect.DeepEqual(body, tc.want) {
			t.Fatalf("Do = %v with the body %v, want %v", err, body, tc.want)
		}
	}

	without := recorded(t, "three-installed.json")
	n := incusos.From(without).Nodes["node-2"]
	n.Pools = nil
	incusos.From(without).Nodes["node-2"] = n

	requireFails(t, gate(without), "node-2 has no pool local")

	done := stepOf(t, p, create).Done
	requireFails(t, done(installed), "node-2's pool local has no volume data")

	there := recorded(t, "three-installed.json")
	incusos.From(there).Nodes["node-2"].Pools[0].Volumes = []string{"data"}

	err := done(there)
	if err != nil {
		t.Fatalf("the volume step's Done on a pool local with a volume data: %v", err)
	}
}
