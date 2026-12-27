package linstor_test

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// The files with the sizes of the recorded volumes' devices, and of looseResource's.
const (
	appSize   = "/sys/block/drbd1001/size"
	imageSize = "/sys/block/drbd1000/size"
	looseSize = "/sys/block/drbd1002/size"
)

// looseResource is a resource on every node whose size isn't exact.
const looseResource = "linstor-db"

// noContainer is why a node gave no size when it has no container to read it through.
const noContainer = "no container runs there"

// withLoose are answers with looseResource in their lists.
func withLoose(answers map[string][]byte) map[string][]byte {
	add := func(uri, entry string) {
		answers[uri] = append(bytes.TrimSuffix(bytes.TrimSpace(answers[uri]), []byte("]")), ","+entry+"]"...)
	}

	for _, node := range []string{"node-1", "node-2", "node-3"} {
		add("/v1/view/resources", `{"name": "`+looseResource+`", "node_name": "`+node+`"}`)
	}

	add("/v1/resource-definitions?with_volume_definitions=true", `{"name": "`+looseResource+`", "volume_definitions": [
		{"volume_number": 0, "size_kib": 1024, "layer_data": [{"type": "DRBD", "data": {"minor_number": 1002}}]}
	]}`)

	return answers
}

// container is a container of the project default on node, that runs.
func container(name, node string) cluster.Instance {
	return cluster.Instance{Project: "default", Name: name, Type: "container", Member: node, Status: "Running"}
}

// sized is a formed cluster of nodes with instances and the recorded volumes and looseResource.
func sized(t *testing.T, nodes []*fake.Node, instances ...cluster.Instance) *model.Cluster {
	t.Helper()

	c := formed(t, nodes, serveController(t, withLoose(recorded(t, "app"))).URL)
	cluster.From(c).Instances = instances

	return c
}

// connections are the requests for SFTP that node saw, in order of their text.
func connections(node *fake.Node) []string {
	return slices.Sorted(slices.Values(slices.DeleteFunc(node.Requests(), func(r string) bool { return !strings.Contains(r, "/sftp") })))
}

// sftpOf is the request for SFTP to the container name of the project default.
func sftpOf(name string) string {
	return "GET /1.0/instances/" + name + "/sftp?project=default"
}

// requireDevices fails the test unless the volume of resource has the device sizes read and the reasons unread, by node.
func requireDevices(t *testing.T, s *linstor.State, resource string, read map[string]int64, unread map[string]string) {
	t.Helper()

	i := slices.IndexFunc(s.Volumes, func(v linstor.VolumeDefinition) bool { return v.Resource == resource })
	if i < 0 {
		t.Fatalf("no volume of %s in %+v, the lists unread %q", resource, s.Volumes, s.Unread)
	}

	got := s.Volumes[i]
	if !maps.Equal(got.Devices, read) || !maps.Equal(got.DevicesUnread, unread) {
		t.Errorf("the devices of %s have the sizes %v, unread %v, want %v and %v", resource, got.Devices, got.DevicesUnread, read, unread)
	}
}

// noting is a transport that notes the status of each request.
type noting struct {
	http.RoundTripper

	mu   *sync.Mutex    // the test's, which several transports share
	seen map[string]int // by path
}

// RoundTrip sends r and notes what it was answered with.
func (n noting) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := n.RoundTripper.RoundTrip(r)
	if err == nil {
		n.mu.Lock()
		defer n.mu.Unlock()

		n.seen[r.URL.Path] = resp.StatusCode
	}

	return resp, err
}

func TestObserveSizes(t *testing.T) {
	nodes := threeNodes(t)
	files := map[string]string{imageSize: "20971520\n", appSize: "20971520\n", looseSize: "2048\n"}

	nodes[0].Files("default", "app-1", files)
	nodes[0].Files("team", "app-2", files)
	nodes[0].Files("default", "app-3", map[string]string{imageSize: "20971520\n", appSize: "20971536\n"})

	other := container("app-2", "node-2")
	other.Project = "team"

	// Of node-1's containers the first by project and name is asked, and no other.
	c := sized(t, nodes, container("web", "node-1"), container("app-1", "node-1"), other, container("app-3", "node-3"))

	var mu sync.Mutex

	seen := map[string]int{}
	target := newTarget(t)
	target.Wrap = func(next http.RoundTripper) http.RoundTripper {
		return noting{RoundTripper: next, mu: &mu, seen: seen}
	}

	s := observe(t, target, c)

	requireDevices(t, s, imageResource, map[string]int64{"node-1": 10485760, "node-2": 10485760, "node-3": 10485760}, nil)
	requireDevices(t, s, appResource, map[string]int64{"node-1": 10485760, "node-2": 10485760, "node-3": 10485768}, nil)
	requireDevices(t, s, looseResource, nil, nil)

	var minors []int
	for _, v := range s.Volumes {
		minors = append(minors, v.Minor)
	}

	if !slices.Equal(minors, []int{1001, 1000, 1002}) {
		t.Errorf("the volumes %+v have the minors %v, want 1001, 1000 and 1002", s.Volumes, minors)
	}

	want := []string{
		"GET /1.0/instances/app-1/sftp?project=default",
		"GET /1.0/instances/app-2/sftp?project=team",
		"GET /1.0/instances/app-3/sftp?project=default",
	}

	got := connections(nodes[0])
	if !slices.Equal(got, want) {
		t.Errorf("the connections are %v, want one for each node: %v", got, want)
	}

	if seen["/1.0/instances/app-1/sftp"] != http.StatusSwitchingProtocols {
		t.Errorf("the run's log would have %v, want the connection to app-1 in it", seen)
	}
}

func TestObserveSizesOfNoExactVolume(t *testing.T) {
	answers := withLoose(recorded(t, "app"))
	definitions := "/v1/resource-definitions?with_volume_definitions=true"
	answers[definitions] = bytes.ReplaceAll(answers[definitions], []byte(`"DrbdOptions/ExactSize": "true"`), []byte(`"DrbdOptions/ExactSize": "false"`))

	nodes := threeNodes(t)
	c := formed(t, nodes, serveController(t, answers).URL)
	cluster.From(c).Instances = []cluster.Instance{container("app-1", "node-1")}
	cluster.From(c).Unread = "no answer" // so nothing looks for the controller's instance

	s := observe(t, newTarget(t), c)
	requireDevices(t, s, appResource, nil, nil)

	got := nodes[0].Requests()
	if !slices.Equal(got, []string{"GET /os/1.0/services/linstor"}) {
		t.Errorf("node-1 saw %v, want the read of its satellite alone", got)
	}
}

func TestObserveSizesPassesOverASilentContainer(t *testing.T) {
	saved := module.DialTimeout

	t.Cleanup(func() { module.DialTimeout = saved })

	module.DialTimeout = time.Second

	nodes := threeNodes(t)
	files := map[string]string{imageSize: "20971520\n", appSize: "20971520\n"}

	// One says nothing before the connection is SFTP's, the other after it.
	nodes[0].HandleFunc("/1.0/instances/a-silent/sftp", func(r *http.Request) (int, any) {
		<-r.Context().Done()

		return http.StatusInternalServerError, "gone"
	})
	nodes[0].Files("default", "b-silent", nil)
	nodes[0].Files("default", "c-app", files)
	nodes[0].Files("default", "d-app", files)

	began := time.Now()
	s := observe(t, newTarget(t), sized(t, nodes,
		container("a-silent", "node-1"), container("c-app", "node-1"),
		container("b-silent", "node-2"), container("d-app", "node-2"),
		container("b-silent", "node-3")))

	took := time.Since(began)
	if took < 2*time.Second || took > 4*time.Second {
		t.Errorf("the observation took %s, want the two seconds a silent container has", took)
	}

	requireDevices(t, s, appResource, map[string]int64{"node-1": 10485760, "node-2": 10485760},
		map[string]string{"node-3": "default/b-silent: the read took over 2s"})
}

func TestObserveSizesWithinTheRequestTimeout(t *testing.T) {
	savedDial, savedRequest := module.DialTimeout, module.RequestTimeout

	t.Cleanup(func() { module.DialTimeout, module.RequestTimeout = savedDial, savedRequest })

	module.DialTimeout, module.RequestTimeout = time.Second, 3*time.Second

	nodes := threeNodes(t)

	var silent []cluster.Instance

	for _, name := range []string{"a", "b", "c", "d"} {
		nodes[0].Files("default", name, nil)
		silent = append(silent, container(name, "node-1"))
	}

	s := observe(t, newTarget(t), sized(t, nodes, silent...))

	unread := "the read of the DRBD devices took over 3s: default/b: context deadline exceeded"
	requireDevices(t, s, appResource, nil, map[string]string{"node-1": unread, "node-2": noContainer, "node-3": noContainer})

	got := connections(nodes[0])
	if len(got) != 2 {
		t.Errorf("the connections are %v, want none after the time was up", got)
	}
}

func TestObserveSizesWithoutAContainer(t *testing.T) {
	nodes := threeNodes(t)
	files := map[string]string{imageSize: "20971520\n", appSize: "20971520\n"}
	nodes[0].Files("default", "app-1", files)
	nodes[0].Files("default", "app-3", files)

	machine, stopped, ready := container("vm", "node-2"), container("off", "node-2"), container("app-3", "node-3")
	machine.Type, stopped.Status, ready.Status = "virtual-machine", "Stopped", "Ready"

	c := sized(t, nodes, container("app-1", "node-1"), machine, stopped, ready)

	s := observe(t, newTarget(t), c)
	requireDevices(t, s, appResource, map[string]int64{"node-1": 10485760, "node-3": 10485760}, map[string]string{"node-2": noContainer})

	cluster.From(c).Unread = "no answer"
	unread := "the instances weren't read: no answer"

	s = observe(t, newTarget(t), c)
	requireDevices(t, s, appResource, nil, map[string]string{"node-1": unread, "node-2": unread, "node-3": unread})

	got := connections(nodes[0])
	if len(got) != 2 {
		t.Errorf("the connections are %v, want two of the first observation and none of the second", got)
	}
}

func TestObserveSizesOfADeviceThatIsMissing(t *testing.T) {
	nodes := threeNodes(t)
	nodes[0].Files("default", "app-1", map[string]string{imageSize: "20971520\n"})
	nodes[0].Files("default", "app-2", map[string]string{imageSize: "abc\n", appSize: "20971520\n"})

	s := observe(t, newTarget(t), sized(t, nodes, container("app-1", "node-1"), container("web", "node-1"), container("app-2", "node-2")))

	requireDevices(t, s, imageResource, map[string]int64{"node-1": 10485760},
		map[string]string{"node-2": `/sys/block/drbd1000/size has "abc"`, "node-3": noContainer})
	requireDevices(t, s, appResource, map[string]int64{"node-2": 10485760},
		map[string]string{"node-1": "/sys/block/drbd1001/size: file does not exist", "node-3": noContainer})

	got := connections(nodes[0])
	if len(got) != 2 {
		t.Errorf("the connections are %v, want none to web", got)
	}
}

func TestObserveSizesOfADeviceThatIsNotUp(t *testing.T) {
	const reason = "/sys/block/drbd1001/size is 0 because the device isn't up"

	nodes := threeNodes(t)
	nodes[0].Files("default", "app-1", map[string]string{imageSize: "20971520\n", appSize: "0\n"})
	nodes[0].Files("default", "app-2", map[string]string{imageSize: "20971520\n", appSize: "20971536\n"})

	c := sized(t, nodes, container("app-1", "node-1"))
	s := observe(t, newTarget(t), c)
	requireDevices(t, s, appResource, nil, map[string]string{"node-1": reason, "node-2": noContainer, "node-3": noContainer})

	want := "the size of containers/incus-volume-app wasn't read (node-1: " + reason + "). No container runs on node-2 or node-3. Start any container on one of them"
	requireError(t, linstor.SizesRead(c), want)
	requireError(t, linstor.NoDrift(c), want)

	c = sized(t, nodes, container("app-1", "node-1"), container("app-2", "node-2"))
	s = observe(t, newTarget(t), c)
	requireDevices(t, s, appResource, map[string]int64{"node-2": 10485768}, map[string]string{"node-1": reason, "node-3": noContainer})

	err := linstor.SizesRead(c)
	if err != nil {
		t.Errorf("SizesRead with the size read on node-2 returned %v, want it to hold", err)
	}

	requireError(t, linstor.NoDrift(c), "the device of containers/incus-volume-app is 8 KiB larger than its exact size")
}

// The device drbd0 is of something else, so it is read for none of them.
func TestObserveSizesWithoutAMinor(t *testing.T) {
	const none = "LINSTOR gives no minor of its device"

	for name, layer := range map[string]string{
		"without a DRBD layer": `{"type": "STORAGE"}`,
		"without its data":     `{"type": "DRBD"}`,
		"without its number":   `{"type": "DRBD", "data": {"volume_number": 0}}`,
		"at 0":                 `{"type": "DRBD", "data": {"minor_number": 0}}`,
	} {
		t.Run(name, func(t *testing.T) {
			answers := recorded(t, "app")
			answers["/v1/resource-definitions?with_volume_definitions=true"] = []byte(`[{"name": "` + appResource + `", "props": {"DrbdOptions/ExactSize": "true"},
				"volume_definitions": [{"volume_number": 0, "size_kib": 1024, "layer_data": [` + layer + `]}]}]`)

			nodes := threeNodes(t)
			nodes[0].Files("default", "app-1", map[string]string{"/sys/block/drbd0/size": "2048\n"})

			c := formed(t, nodes, serveController(t, answers).URL)
			cluster.From(c).Instances = []cluster.Instance{container("app-1", "node-1")}

			requireDevices(t, observe(t, newTarget(t), c), appResource, nil, map[string]string{"node-1": none, "node-2": none, "node-3": none})

			asked := connections(nodes[0])
			if len(asked) != 0 {
				t.Errorf("the connections are %v, want none", asked)
			}
		})
	}
}

func TestObserveSizesOverAConnectionThatBreaks(t *testing.T) {
	const count = 40 // more than are read at once, so some are read when the last is asked for

	var definitions, views []string

	broken, whole := map[string]string{}, map[string]string{}

	for i := range count {
		name, file := fmt.Sprintf("volume-%02d", i), fmt.Sprintf("/sys/block/drbd%d/size", 2000+i)
		broken[file], whole[file] = "20971536\n", "20971520\n"

		definitions = append(definitions, fmt.Sprintf(`{"name": %q, "props": {"DrbdOptions/ExactSize": "true"}, "volume_definitions": [
			{"volume_number": 0, "size_kib": 10485760, "layer_data": [{"type": "DRBD", "data": {"minor_number": %d}}]}
		]}`, name, 2000+i))
		views = append(views, fmt.Sprintf(`{"name": %q, "node_name": "node-1"}, {"name": %q, "node_name": "node-2"}`, name, name))
	}

	broken[fmt.Sprintf("/sys/block/drbd%d/size", 2000+count-1)] = fake.Broken

	answers := recorded(t, "app")
	answers["/v1/view/resources"] = []byte("[" + strings.Join(views, ",") + "]")
	answers["/v1/resource-definitions?with_volume_definitions=true"] = []byte("[" + strings.Join(definitions, ",") + "]")

	nodes := threeNodes(t)
	nodes[0].Files("default", "a-broken", broken)
	nodes[0].Files("default", "b-whole", whole)

	c := formed(t, nodes, serveController(t, answers).URL)
	cluster.From(c).Instances = []cluster.Instance{container("a-broken", "node-1"), container("b-whole", "node-1"), container("a-broken", "node-2")}

	volumes := observe(t, newTarget(t), c).Volumes
	if len(volumes) != count {
		t.Fatalf("%d volumes were observed, want %d", len(volumes), count)
	}

	for _, v := range volumes {
		if !maps.Equal(v.Devices, map[string]int64{"node-1": 10485760}) || len(v.DevicesUnread) != 1 || !strings.HasPrefix(v.DevicesUnread["node-2"], "default/a-broken: ") {
			t.Errorf("the device of %s has the sizes %v, unread %v, want node-1's from the second container and why node-2's broke", v.Resource, v.Devices, v.DevicesUnread)
		}
	}

	// A connection that breaks after the handshake isn't tried again.
	want := []string{sftpOf("a-broken"), sftpOf("a-broken"), sftpOf("b-whole")}

	got := connections(nodes[0])
	if !slices.Equal(got, want) {
		t.Errorf("the connections are %v, want one to each container of a node, %v", got, want)
	}
}

func TestObserveSizesOverAConnectionThatEndsInTheHandshake(t *testing.T) {
	nodes := threeNodes(t)
	files := map[string]string{imageSize: "20971520\n", appSize: "20971520\n"}

	for name, hangUps := range map[string]int{"once": 1, "twice": 2, "twice-too": 2, "web": 0} {
		nodes[0].Files("default", name, files)
		nodes[0].HangUp("default", name, hangUps)
	}

	s := observe(t, newTarget(t), sized(t, nodes,
		container("once", "node-1"),
		container("twice", "node-2"),
		container("twice-too", "node-3"), container("web", "node-3")))

	requireDevices(t, s, appResource, map[string]int64{"node-1": 10485760, "node-3": 10485760}, map[string]string{
		"node-2": "default/twice: error receiving version packet from server: server unexpectedly closed connection: unexpected EOF",
	})

	want := []string{sftpOf("once"), sftpOf("once"), sftpOf("twice-too"), sftpOf("twice-too"), sftpOf("twice"), sftpOf("twice"), sftpOf("web")}

	got := connections(nodes[0])
	if !slices.Equal(got, want) {
		t.Errorf("the connections are %v, want %v", got, want)
	}
}

func TestObserveSizesThroughNoContainer(t *testing.T) {
	nodes := threeNodes(t)
	nodes[0].HandleFunc("/1.0/instances/app-1/sftp", func(*http.Request) (int, any) { return http.StatusInternalServerError, "no forkfile" })

	c := sized(t, nodes, container("app-1", "node-1"), container("gone", "node-2"), container("app-1", "node-2"))

	s := observe(t, newTarget(t), c)
	requireDevices(t, s, appResource, nil, map[string]string{
		"node-1": "default/app-1: 500 Internal Server Error no forkfile",
		"node-2": "default/gone: 404 Not Found not found",
		"node-3": noContainer,
	})

	for name, member := range c.Members {
		member.Status = model.Blocked
		c.Members[name] = member
	}

	s = observe(t, newTarget(t), c)
	requireDevices(t, s, appResource, nil, map[string]string{
		"node-1": "no member of test is online", "node-2": "no member of test is online", "node-3": noContainer,
	})
}

// withVolume is inSync with v, of the app, as its only volume.
func withVolume(t *testing.T, v linstor.VolumeDefinition) *model.Cluster {
	t.Helper()

	return changed(t, func(s *linstor.State) {
		v.Resource, v.SizeKiB = "app", 10485760
		s.Volumes = []linstor.VolumeDefinition{v}
	})
}

func TestSizesRead(t *testing.T) {
	const failed = "default/app: the read took over 10s"

	for _, tc := range []struct {
		name string
		v    linstor.VolumeDefinition
		want string // "" when it holds
	}{
		{
			"on one of three members",
			linstor.VolumeDefinition{Exact: true, Devices: map[string]int64{"node-1": 10485760}, DevicesUnread: map[string]string{"node-2": failed, "node-3": noContainer}},
			"",
		},
		{
			"on none, all without a container",
			linstor.VolumeDefinition{Exact: true, DevicesUnread: map[string]string{"node-2": noContainer, "node-3": noContainer}},
			"the size of containers/incus-volume-app wasn't read, no container runs on node-2 or node-3. Start any container on one of them",
		},
		{
			"on the only one, without a container",
			linstor.VolumeDefinition{Exact: true, DevicesUnread: map[string]string{"node-2": noContainer}},
			"the size of containers/incus-volume-app wasn't read, no container runs on node-2. Start any container there",
		},
		{
			"on the only one, the read failed",
			linstor.VolumeDefinition{Exact: true, DevicesUnread: map[string]string{"node-2": failed}},
			"the size of containers/incus-volume-app wasn't read (node-2: " + failed + ")",
		},
		{
			"on none, one read failed and one is without a container",
			linstor.VolumeDefinition{Exact: true, DevicesUnread: map[string]string{"node-2": failed, "node-3": noContainer}},
			"the size of containers/incus-volume-app wasn't read (node-2: " + failed + "). No container runs on node-3. Start any container there",
		},
		{
			"on none, one read failed and two are without a container",
			linstor.VolumeDefinition{Exact: true, DevicesUnread: map[string]string{"node-1": failed, "node-2": noContainer, "node-3": noContainer}},
			"the size of containers/incus-volume-app wasn't read (node-1: " + failed + "). No container runs on node-2 or node-3. Start any container on one of them",
		},
		{
			"on none, two reads failed",
			linstor.VolumeDefinition{Exact: true, DevicesUnread: map[string]string{"node-2": failed, "node-3": "boom"}},
			"the size of containers/incus-volume-app wasn't read (node-2: " + failed + " and node-3: boom)",
		},
		{"in a model that has no word on it", linstor.VolumeDefinition{Exact: true}, "the size of containers/incus-volume-app wasn't read"},
		{"of a size that isn't exact", linstor.VolumeDefinition{}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := withVolume(t, tc.v)

			for name, check := range map[string]model.Check{"SizesRead": linstor.SizesRead, "NoDrift": linstor.NoDrift} {
				err := check(c)
				if tc.want == "" && err != nil || tc.want != "" && (err == nil || err.Error() != tc.want) {
					t.Errorf("%s returned %v, want %q", name, err, tc.want)
				}
			}
		})
	}

	// A virtual machine's resource has two volumes, whose failures read the same.
	c := withVolume(t, linstor.VolumeDefinition{Exact: true, DevicesUnread: map[string]string{"node-2": "boom"}})
	s := linstor.From(c)
	s.Volumes = append(s.Volumes, s.Volumes[0])
	s.Volumes[1].Number = 1
	requireError(t, linstor.SizesRead(c), "the size of containers/incus-volume-app wasn't read (node-2: boom)")

	// Without a replica there is no device.
	s.Resources[0].Replicas = []linstor.Replica{}

	err := errors.Join(linstor.SizesRead(c), linstor.NoDrift(c))
	if err != nil {
		t.Errorf("of a volume without a replica the checks returned %v, want them to hold", err)
	}
}

// connect sets the state of the link to peer that the app's replica on node has.
func connect(c *model.Cluster, node, peer, state string) {
	for _, r := range linstor.From(c).Resources[0].Replicas {
		if r.Node == node {
			r.Connections[peer] = state
		}
	}
}

func TestSizesReadOfAReplicaWithoutItsPeers(t *testing.T) {
	const (
		exact  = 10485760
		larger = 10485768
		grew   = "the device of containers/incus-volume-app is 8 KiB larger than its exact size"
	)

	alone := withVolume(t, linstor.VolumeDefinition{Exact: true, Devices: map[string]int64{"node-1": exact}, DevicesUnread: map[string]string{"node-2": noContainer, "node-3": noContainer}})
	connect(alone, "node-1", "node-2", "StandAlone")

	// node-3's size would count, but nothing goes on before LINSTOR is in sync, and then node-1's does.
	want := "the size of containers/incus-volume-app wasn't read (node-1: its replica isn't connected to node-2 and node-2: its replica isn't connected to node-1). Bring back the link between node-1 and node-2"
	requireError(t, linstor.SizesRead(alone), want)
	requireError(t, linstor.NoDrift(alone), want)

	// node-3's replica has no disk, so node-1 lacks no size with it.
	connect(alone, "node-1", "node-3", "Connecting")
	requireError(t, linstor.SizesRead(alone), "the size of containers/incus-volume-app wasn't read (node-1: its replica isn't connected to node-2 and node-2: its replica isn't connected to node-1 and node-3: its replica isn't connected to node-1). Bring back the links between node-1 and node-2 and between node-1 and node-3")

	connect(alone, "node-1", "node-2", "Connected")
	requireNoError(t, "without a link to the diskless replica", linstor.SizesRead(alone), linstor.NoDrift(alone))

	// Another member's reading counts, and the one of the replica that lost it doesn't.
	other := withVolume(t, linstor.VolumeDefinition{Exact: true, Devices: map[string]int64{"node-1": exact, "node-3": exact}})
	connect(other, "node-1", "node-2", "StandAlone")
	requireNoError(t, "with node-3's device read", linstor.SizesRead(other), linstor.NoDrift(other))

	// A device that is larger has grown, whatever its replica lost.
	linstor.From(other).Volumes[0].Devices["node-1"] = larger
	requireNoError(t, "with node-1's device larger", linstor.SizesRead(other))
	requireError(t, linstor.NoDrift(other), grew)

	// A satellite of another version gives no connections, so they are what its peers say.
	mismatch := withVolume(t, linstor.VolumeDefinition{Exact: true, Devices: map[string]int64{"node-3": exact}})
	setConnection(linstor.From(mismatch), "node-3", "VERSION_MISMATCH")
	linstor.From(mismatch).Resources[0].Replicas[2].Connections = map[string]string{}
	requireNoError(t, "of a satellite of another version", linstor.SizesRead(mismatch), linstor.NoDrift(mismatch))

	connect(mismatch, "node-2", "node-3", "Connecting")
	requireError(t, linstor.SizesRead(mismatch), "the size of containers/incus-volume-app wasn't read (node-3: its replica isn't connected to node-2). Bring back the link between node-2 and node-3")
}

func TestASizeBehindALostLinkGoesOn(t *testing.T) {
	const (
		exact  = 10485760
		unread = "the size of containers/incus-volume-app wasn't read (node-1: its replica isn't connected to node-2 and "
		apart  = "node-2: its replica isn't connected to node-1"
	)

	// The satellites of node-1 and node-3 are of another version than the controller's, so only node-2 gives links.
	mismatched := func(c *model.Cluster) {
		s := linstor.From(c)
		connect(c, "node-2", "node-1", "Connecting")

		for i, node := range map[int]string{0: "node-1", 2: "node-3"} {
			setConnection(s, node, "VERSION_MISMATCH")
			s.Resources[0].Replicas[i].Connections = map[string]string{}
		}
	}

	for name, tc := range map[string]struct {
		unread map[string]string // why a node gave no size, node-1's device is read where it has no reason here
		change func(c *model.Cluster)
		want   string
		then   string // what is left to say once the links are back, "" for nothing
		read   string // the node whose device is read once that is followed
	}{
		"with every other link known": {
			map[string]string{"node-2": noContainer, "node-3": noContainer},
			func(*model.Cluster) {},
			unread + apart + "). Bring back the link between node-1 and node-2", "", "",
		},
		"with both links lost": {
			map[string]string{"node-2": noContainer, "node-3": noContainer},
			func(c *model.Cluster) { connect(c, "node-1", "node-3", "StandAlone") },
			strings.Replace(unread, "node-2 and", "node-2 or node-3 and", 1) + apart + " and node-3: its replica isn't connected to node-1). Bring back the links between node-1 and node-2 and between node-1 and node-3", "", "",
		},
		"with the other link unknown": {
			map[string]string{"node-2": noContainer, "node-3": noContainer},
			mismatched,
			unread + apart + "). Bring back the link between node-1 and node-2, and start a container on node-2",
			", no container runs on node-2. Start any container there", "node-2",
		},
		"with the other link unknown and node-3's read failed": {
			map[string]string{"node-2": noContainer, "node-3": "boom"},
			mismatched,
			unread + apart + " and node-3: boom). Bring back the link between node-1 and node-2, and start a container on node-2",
			" (node-3: boom). No container runs on node-2. Start any container there", "node-2",
		},
		// A container on node-3 would read a size that doesn't count.
		"with the other link unknown and node-2's read failed": {
			map[string]string{"node-2": "boom", "node-3": noContainer},
			mismatched,
			unread + "node-2: boom). Bring back the link between node-1 and node-2",
			" (node-2: boom)", "node-2",
		},
		"with no container on any node": {
			map[string]string{"node-1": noContainer, "node-2": noContainer, "node-3": noContainer},
			func(c *model.Cluster) {
				setConnection(linstor.From(c), "node-3", "VERSION_MISMATCH")
				linstor.From(c).Resources[0].Replicas[2].Connections = map[string]string{}
			},
			unread + apart + "). Bring back the link between node-1 and node-2, and start a container on node-1 or node-2 or node-3 whose disks aren't on LINSTOR",
			", no container runs on node-1 or node-2 or node-3. Start a container on one of them whose disks aren't on LINSTOR", "node-1",
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := withVolume(t, linstor.VolumeDefinition{Exact: true, Devices: map[string]int64{"node-1": exact}, DevicesUnread: tc.unread})
			if tc.unread["node-1"] != "" {
				linstor.From(c).Volumes[0].Devices = map[string]int64{}
			}

			third := &linstor.From(c).Resources[0].Replicas[2]
			third.Diskless, third.Disks = false, []string{"UpToDate"}

			connect(c, "node-1", "node-2", "StandAlone")
			tc.change(c)
			requireError(t, linstor.SizesRead(c), tc.want)

			for _, r := range linstor.From(c).Resources[0].Replicas {
				for peer := range r.Connections {
					r.Connections[peer] = "Connected"
				}
			}

			if tc.then != "" {
				requireError(t, linstor.SizesRead(c), "the size of containers/incus-volume-app wasn't read"+tc.then)

				linstor.From(c).Volumes[0].Devices[tc.read] = exact
				delete(linstor.From(c).Volumes[0].DevicesUnread, tc.read)
			}

			requireHold(t, rebooting(t, c, "node-1").Gates(), c)
		})
	}
}

// requireNoError fails the test unless every one of checks returned nil.
func requireNoError(t *testing.T, when string, checks ...error) {
	t.Helper()

	err := errors.Join(checks...)
	if err != nil {
		t.Fatalf("%s the checks returned %v, want them to hold", when, err)
	}
}

// An update has every satellite at VERSION_MISMATCH for a while, and a volume can have grown since a device at the exact size lost its peers.
func TestAnOldSizeWithoutLinks(t *testing.T) {
	const (
		exact  = 10485760
		unread = "the size of containers/incus-volume-app wasn't read"
	)

	for _, tc := range []struct {
		name    string
		devices map[string]int64
		unread  map[string]string
		online  bool // node-1's satellite is ONLINE and connected to the others
		read    string
		drift   string // what NoDrift says when SizesRead holds
	}{
		{"one member without a container", map[string]int64{"node-1": exact, "node-2": exact}, map[string]string{"node-3": noContainer}, false, unread + ", no satellite gives its links and no container runs on node-3. Start a container on it whose disks aren't on LINSTOR", ""},
		{"two members without a container", map[string]int64{"node-1": exact}, map[string]string{"node-2": noContainer, "node-3": noContainer}, false, unread + ", no satellite gives its links and no container runs on node-2 and node-3. Start a container on each of them whose disks aren't on LINSTOR", ""},
		{"a read that failed", map[string]int64{"node-1": exact}, map[string]string{"node-2": "boom", "node-3": noContainer}, false, unread + " (node-2: boom). No satellite gives its links and no container runs on node-3. Start a container on it whose disks aren't on LINSTOR", ""},
		{"a read that failed alone", map[string]int64{"node-1": exact, "node-3": exact}, map[string]string{"node-2": "boom"}, false, unread + " (node-2: boom). No satellite gives its links", ""},
		{"every device read", map[string]int64{"node-1": exact, "node-2": exact, "node-3": exact}, nil, false, "", ""},
		{"a larger device", map[string]int64{"node-1": exact + 8}, map[string]string{"node-2": noContainer, "node-3": noContainer}, false, "", "the device of containers/incus-volume-app is 8 KiB larger than its exact size"},
		{"links that a peer gives", nil, map[string]string{"node-1": "boom", "node-2": noContainer, "node-3": noContainer}, true, unread + " (node-1: boom). No container runs on node-2. Start a container on it whose disks aren't on LINSTOR", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := withVolume(t, linstor.VolumeDefinition{Exact: true, Devices: tc.devices, DevicesUnread: tc.unread})
			s := linstor.From(c)

			for i, r := range s.Resources[0].Replicas {
				if tc.online && r.Node == "node-1" {
					continue
				}

				setConnection(s, r.Node, "VERSION_MISMATCH")
				s.Resources[0].Replicas[i] = linstor.Replica{Node: r.Node, Diskless: r.Diskless, Disks: []string{""}, Connections: map[string]string{}}
			}

			for name, got := range map[string]struct {
				err  error
				want string
			}{"SizesRead": {linstor.SizesRead(c), tc.read}, "NoDrift": {linstor.NoDrift(c), tc.read + tc.drift}} {
				if got.want == "" && got.err != nil || got.want != "" && (got.err == nil || got.err.Error() != got.want) {
					t.Errorf("%s returned %v, want %q", name, got.err, got.want)
				}
			}
		})
	}
}

func TestNoDrift(t *testing.T) {
	grown := map[string]int64{"node-1": 10485768, "node-2": 10485768, "node-3": 10485768}
	requireError(t, linstor.NoDrift(withVolume(t, linstor.VolumeDefinition{Exact: true, Devices: grown})),
		"the device of containers/incus-volume-app is 8 KiB larger than its exact size")

	c := changed(t, func(s *linstor.State) {
		s.Resources[1].IncusName = "incus-volume-0"
		s.Volumes = []linstor.VolumeDefinition{
			{Resource: "image", SizeKiB: 1024, Exact: true, DevicesUnread: map[string]string{"node-1": "boom"}},
			{Resource: "linstor-db", SizeKiB: 1024, Exact: true, Devices: map[string]int64{"node-1": 1024, "node-2": 1028}},
		}
	})
	requireError(t, linstor.NoDrift(c), "the size of images/incus-volume-0 wasn't read (node-1: boom), the device of linstor-db is 4 KiB larger than its exact size")

	for name, v := range map[string]linstor.VolumeDefinition{
		"at its exact size":  {Exact: true, Devices: map[string]int64{"node-1": 10485760}},
		"without exact size": {Devices: grown},
	} {
		err := linstor.NoDrift(withVolume(t, v))
		if err != nil {
			t.Errorf("NoDrift of a volume %s returned %v, want it to hold", name, err)
		}
	}
}
