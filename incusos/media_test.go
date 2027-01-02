package incusos_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	"github.com/lxc/incus-os/incus-osd/api/images"
	osseed "github.com/lxc/incus-os/incus-osd/api/seed"
	"github.com/lxc/incus/v7/shared/cliconfig"
	"go.yaml.in/yaml/v4"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/fake"
	releases "hosaka.cc/virga/internal/release"
	"hosaka.cc/virga/internal/seed"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	public "hosaka.cc/virga/release"
	"hosaka.cc/virga/topology"
)

// rawFile is the raw image of release B for x86_64.
const rawFile = "x86_64/IncusOS_B.img.gz"

// wireguardKey is a secret in node-1's network seed.
const wireguardKey = "PRIVATE-WIREGUARD"

// mediaOptions are the options for node-1's image of release B, on stable at an upstream whose raw image is a GPT with the partitions labels, its index signed under the test's root. The working directory is a new one.
func mediaOptions(t *testing.T, labels ...string) incusos.MediaOptions {
	t.Helper()

	image, err := os.ReadFile(fake.GPTImage(t, labels...).Name())
	if err != nil {
		t.Fatalf("the raw image: %v", err)
	}

	var zipped bytes.Buffer

	zw := gzip.NewWriter(&zipped)
	_, err = zw.Write(image)

	err = errors.Join(err, zw.Close())
	if err != nil {
		t.Fatalf("the raw image: %v", err)
	}

	sum := sha256.Sum256(zipped.Bytes())

	b := releaseOn("B", "stable")
	b.Files = []images.UpdateFile{{
		Architecture: images.UpdateFileArchitecture64BitX86,
		Filename:     rawFile,
		Sha256:       hex.EncodeToString(sum[:]),
		Type:         images.UpdateFileTypeImageRaw,
	}}

	signed, root := fake.SignedIndexBy(t, images.Index{Format: "1.0", Updates: []images.UpdateFull{b}})
	incusos.SetRoot(t, root)

	mux := http.NewServeMux()
	mux.HandleFunc("/index.sjson", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(signed) })
	mux.HandleFunc("/B/"+rawFile, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(zipped.Bytes()) })

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	t.Chdir(t.TempDir())

	return incusos.MediaOptions{
		Topology: &topology.Topology{Name: "home", Timezone: "UTC", Nodes: []topology.Node{
			{Name: "node-1", Hardware: topology.Hardware{
				Install: &osseed.Install{Version: "1"},
				Network: &osseed.Network{Version: "1", SystemNetworkConfig: osapi.SystemNetworkConfig{
					Wireguard: []osapi.SystemNetworkWireguard{{Name: "wg0", PrivateKey: wireguardKey}},
				}},
			}},
			{Name: "node-2"},
		}},
		Node:              "node-1",
		Architecture:      "x86_64",
		Store:             &public.Store{Dir: t.TempDir(), Upstream: server.URL},
		ClientCertificate: "PEM",
	}
}

// seedOf is the seed file name in the second partition of the image at path.
func seedOf(t *testing.T, path, name string) []byte {
	t.Helper()

	image, err := os.Open(path)
	if err != nil {
		t.Fatalf("the image: %v", err)
	}

	defer image.Close()

	for tr := tar.NewReader(io.NewSectionReader(image, (2048+2048)*512, 1<<20)); ; {
		h, err := tr.Next()
		if err != nil {
			t.Fatalf("no %s in the seed partition of %s: %v", name, path, err)
		}

		if h.Name != name {
			continue
		}

		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		return data
	}
}

// expectNoOutput fails the test when the working directory has a file.
func expectNoOutput(t *testing.T, when string) {
	t.Helper()

	files, err := os.ReadDir(".")
	if err != nil || len(files) != 0 {
		t.Fatalf("%s left %v, %v, want no file", when, files, err)
	}
}

func TestMedia(t *testing.T) {
	o := mediaOptions(t, "esp", "seed-data", "root")

	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}

	path, err := incusos.Media(t.Context(), o)
	if err != nil || path != filepath.Join(dir, "node-1-B.img") {
		t.Fatalf("Media = %s, %v, want node-1-B.img in %s", path, err, dir)
	}

	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 || info.Size() != 5*2048*512 {
		t.Fatalf("the image is %v, %v, want the whole raw image with mode 0600", info, err)
	}

	var incus osseed.Incus

	err = yaml.Unmarshal(seedOf(t, path, "incus.yaml"), &incus)
	if err != nil || incus.Preseed == nil || len(incus.Preseed.Certificates) != 1 || incus.Preseed.Certificates[0].Certificate != "PEM" {
		t.Fatalf("incus.yaml is %+v, %v, want the client's certificate in it", incus, err)
	}
}

func TestMediaRefuses(t *testing.T) {
	refusals := []struct {
		name   string
		change func(o *incusos.MediaOptions)
		want   string // in the error
	}{
		{"a node the topology lacks", func(o *incusos.MediaOptions) { o.Node = "node-9" }, "node-9"},
		{"a node with no hardware.install", func(o *incusos.MediaOptions) { o.Node = "node-2" }, "hardware.install"},
		{"no client certificate", func(o *incusos.MediaOptions) { o.ClientCertificate = "" }, "incus remote generate-certificate"},
	}

	for _, r := range refusals {
		o := mediaOptions(t, "esp", "seed-data")
		r.change(&o)

		_, err := incusos.Media(t.Context(), o)
		if !errors.Is(err, op.ErrRefused) || !strings.Contains(err.Error(), r.want) {
			t.Fatalf("%s: Media = %v, want ErrRefused with %s in it", r.name, err, r.want)
		}

		expectNoOutput(t, r.name)
	}
}

func TestMediaRefusesANodeWithoutTheInterface(t *testing.T) {
	const refused = "node-3: hardware.network has no interface, bond or VLAN named br0, which a module's section of the topology names, such as the parent of a network in the cluster section"

	for _, tc := range []struct {
		name    string
		network *osapi.SystemNetworkConfig
		refused bool
	}{
		{"other names", &osapi.SystemNetworkConfig{
			Interfaces: []osapi.SystemNetworkInterface{{Name: "lan"}},
			Bonds:      []osapi.SystemNetworkBond{{Name: "bond0"}},
			VLANs:      []osapi.SystemNetworkVLAN{{Name: "vlan10"}},
		}, true},
		{"a WireGuard tunnel", &osapi.SystemNetworkConfig{Wireguard: []osapi.SystemNetworkWireguard{{Name: "br0"}}}, true},
		{"a loopback", &osapi.SystemNetworkConfig{Loopbacks: []osapi.SystemNetworkLoopback{{Name: "br0"}}}, true},
		{"an interface", &osapi.SystemNetworkConfig{Interfaces: []osapi.SystemNetworkInterface{{Name: "br0"}}}, false},
		{"a bond", &osapi.SystemNetworkConfig{Bonds: []osapi.SystemNetworkBond{{Name: "br0"}}}, false},
		{"a VLAN", &osapi.SystemNetworkConfig{VLANs: []osapi.SystemNetworkVLAN{{Name: "br0"}}}, false},
		{"no hardware.network", nil, false},
	} {
		o := mediaOptions(t, "esp", "seed-data")
		o.Node = "node-3"
		o.Seeds = module.Seeds{Interfaces: []string{"br0"}}

		hardware := topology.Hardware{Install: &osseed.Install{Version: "1"}}
		if tc.network != nil {
			hardware.Network = &osseed.Network{Version: "1", SystemNetworkConfig: *tc.network}
		}

		o.Topology.Nodes = append(o.Topology.Nodes, topology.Node{Name: "node-3", Hardware: hardware})

		_, err := incusos.Media(t.Context(), o)
		if !tc.refused {
			if err != nil {
				t.Fatalf("%s: Media = %v, want an image", tc.name, err)
			}

			continue
		}

		if !errors.Is(err, op.ErrRefused) || !strings.HasSuffix(err.Error(), refused) {
			t.Fatalf("%s: Media = %v, want ErrRefused: %s", tc.name, err, refused)
		}

		expectNoOutput(t, tc.name)
	}
}

func TestMediaRefusesLeftOutFields(t *testing.T) {
	for _, tc := range []struct {
		name  string
		marks func(h *topology.Hardware)
		want  string
	}{
		{"one", func(h *topology.Hardware) {
			h.Network.Wireguard[0].PrivateKey = incusos.LeftOut
		}, "hardware has 1 field that virga init left out, network.wireguard[0].private_key."},
		{"two", func(h *topology.Hardware) {
			h.Network.Wireguard[0].PrivateKey = incusos.LeftOut
			h.Provider = &osseed.Provider{SystemProviderConfig: osapi.SystemProviderConfig{Config: map[string]string{"token": incusos.LeftOut}}}
		}, "hardware has 2 fields that virga init left out, network.wireguard[0].private_key and provider.config.token."},
		{"three", func(h *topology.Hardware) {
			h.Network.Wireguard[0].PrivateKey = incusos.LeftOut
			h.Provider = &osseed.Provider{SystemProviderConfig: osapi.SystemProviderConfig{Config: map[string]string{"server_token": incusos.LeftOut, "token": incusos.LeftOut}}}
		}, "hardware has 3 fields that virga init left out, network.wireguard[0].private_key, provider.config.server_token and provider.config.token."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := mediaOptions(t, "esp", "seed-data")
			tc.marks(&o.Topology.Nodes[0].Hardware)

			upstream := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				t.Errorf("the release was looked up: %s", r.URL.Path)
			}))
			t.Cleanup(upstream.Close)

			o.Store.Upstream = upstream.URL

			_, err := incusos.Media(t.Context(), o)

			want := "node node-1: " + tc.want + " Put the value in, or remove the field"
			if !errors.Is(err, op.ErrRefused) || !strings.HasSuffix(err.Error(), want) {
				t.Fatalf("Media = %v, want ErrRefused ending in %s", err, want)
			}

			expectNoOutput(t, "the refusal")
		})
	}
}

func TestMediaRefusesAnOutputThatExists(t *testing.T) {
	create := func(path string) {
		err := os.WriteFile(path, []byte("mine"), 0o600)
		if err != nil {
			t.Fatalf("the existing output: %v", err)
		}
	}

	refusals := []struct {
		name   string
		output string
		change func(o *incusos.MediaOptions)
		stored bool // the refusal comes once the release is in the store
	}{
		{"a named output, with upstream unreachable", "stick.img", func(o *incusos.MediaOptions) {
			create("stick.img")

			o.Output = "stick.img"
			o.Store.Client = &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
				return nil, errors.New("upstream is unreachable")
			})}
		}, false},
		{"the default output", "node-1-B.img", func(*incusos.MediaOptions) { create("node-1-B.img") }, false},
		{"an output that appears during the download", "node-1-B.img", func(o *incusos.MediaOptions) {
			o.Store.Client = afterDownload(func() { create("node-1-B.img") })
		}, true},
	}

	for _, r := range refusals {
		o := mediaOptions(t, "esp", "seed-data")
		r.change(&o)

		_, err := incusos.Media(t.Context(), o)
		if !errors.Is(err, op.ErrRefused) || !strings.Contains(err.Error(), r.output) {
			t.Fatalf("%s: Media = %v, want ErrRefused naming it", r.name, err)
		}

		content, err := os.ReadFile(r.output)
		if err != nil || string(content) != "mine" {
			t.Fatalf("%s holds %.20q, %v, want it unchanged", r.name, content, err)
		}

		stored, err := os.ReadDir(o.Store.Dir)
		if err != nil || len(stored) > 0 != r.stored {
			t.Fatalf("%s: the store holds %v, %v, want a release in it to be %t", r.name, stored, err, r.stored)
		}
	}
}

func TestMediaOfAnIndexSignedByAnother(t *testing.T) {
	o := mediaOptions(t, "esp", "seed-data")

	_, other := signedOffer(t)
	incusos.SetRoot(t, other)

	_, err := incusos.Media(t.Context(), o)
	if !errors.Is(err, releases.ErrSignature) || !strings.Contains(err.Error(), "isn't signed by upstream") {
		t.Fatalf("Media with an index signed by another root = %v, want it to say so", err)
	}

	expectNoOutput(t, "an index signed by another root")

	_, err = os.Stat(filepath.Join(o.Store.Dir, "B", rawFile))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the raw image in the store: %v, want it not downloaded", err)
	}
}

// closing is a body that calls closed once it's closed.
type closing struct {
	io.ReadCloser
	closed func()
}

func (c closing) Close() error {
	c.closed()

	return c.ReadCloser.Close()
}

// afterDownload is a client that calls do once the raw image's download has ended.
func afterDownload(do func()) *http.Client {
	return &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		resp, err := http.DefaultTransport.RoundTrip(r)
		if err == nil && strings.HasSuffix(r.URL.Path, rawFile) {
			resp.Body = closing{resp.Body, do}
		}

		return resp, err
	})}
}

func TestFailedMediaLeavesNoFile(t *testing.T) {
	// Nothing is left to download then, so the copy is what the cancel interrupts.
	interrupt := func(o *incusos.MediaOptions, cancel context.CancelFunc) {
		o.Store.Client = afterDownload(cancel)
	}

	failures := []struct {
		name   string
		labels []string
		change func(o *incusos.MediaOptions, cancel context.CancelFunc)
		want   string // in the error
	}{
		{"no seed partition", []string{"esp", "other"}, func(*incusos.MediaOptions, context.CancelFunc) {}, "seed-data"},
		{"no raw image for the architecture", []string{"esp", "seed-data"}, func(o *incusos.MediaOptions, _ context.CancelFunc) { o.Architecture = "riscv64" }, "riscv64"},
		{"an interrupted copy", []string{"esp", "seed-data"}, interrupt, context.Canceled.Error()},
	}

	for _, f := range failures {
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)

		o := mediaOptions(t, f.labels...)
		f.change(&o, cancel)

		_, err := incusos.Media(ctx, o)
		if err == nil || errors.Is(err, op.ErrRefused) || !strings.Contains(err.Error(), f.want) {
			t.Fatalf("%s: Media = %v, want an error that is no refusal, with %s in it", f.name, err, f.want)
		}

		if strings.Contains(err.Error(), wireguardKey) {
			t.Fatalf("%s: the error %v holds the network seed's key", f.name, err)
		}

		expectNoOutput(t, f.name)
	}
}

func TestMediaCommand(t *testing.T) {
	o := mediaOptions(t, "esp", "seed-data")
	conf := t.TempDir()

	t.Setenv("INCUS_CONF", conf)
	t.Setenv("INCUS_GLOBAL_CONF", t.TempDir())

	media := incusos.Module{}.Locals()[0]
	values := map[string][]string{"node": {"node-1"}, "architecture": {"x86_64"}, "output": {"stick.img"}}

	var out bytes.Buffer

	seeds := func(node string) module.Seeds { return module.Seeds{Applications: []string{"app-of-" + node}} }
	certificate := func(remote string) (string, error) {
		conf, err := cliconfig.LoadConfig("")
		if err != nil {
			return "", err
		}

		return engine.ClientCertificate(conf, remote)
	}

	in := op.LocalInput{Topology: o.Topology, Store: o.Store, Seeds: seeds, ClientCertificate: certificate, Out: &out}

	// Without its key, the certificate is replaced by the pair incus remote generate-certificate makes.
	for _, file := range []string{"client.crt", "client.key"} {
		err := media.Run(t.Context(), in, values)
		if !errors.Is(err, op.ErrRefused) || !strings.Contains(err.Error(), "incus remote generate-certificate") || strings.Contains(err.Error(), wireguardKey) {
			t.Fatalf("media without %s = %v, want ErrRefused saying how to make it, without the network seed's key", file, err)
		}

		expectNoOutput(t, "media without "+file)

		err = os.WriteFile(filepath.Join(conf, file), []byte("PEM of "+file), 0o600)
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
	}

	err := media.Run(t.Context(), in, values)
	if err != nil {
		t.Fatalf("media: %v", err)
	}

	path, err := filepath.Abs("stick.img")
	if err != nil {
		t.Fatalf("Abs: %v", err)
	}

	if out.String() != "wrote "+path+": IncusOS B for node-1. Write the whole file to a USB stick\n" {
		t.Fatalf("media printed %q", out.String())
	}

	if strings.Contains(out.String(), wireguardKey) || !bytes.Contains(seedOf(t, path, "network.yaml"), []byte(wireguardKey)) {
		t.Fatalf("media printed %q, want the network seed's key in the image alone", out.String())
	}

	if !bytes.Contains(seedOf(t, path, "incus.yaml"), []byte("PEM of client.crt")) {
		t.Fatal("incus.yaml doesn't hold the certificate in client.crt")
	}

	if !bytes.Contains(seedOf(t, path, "applications.yaml"), []byte("app-of-node-1")) {
		t.Fatal("applications.yaml doesn't list the modules' application for node-1")
	}

	o.Topology.Nodes[0].Hardware.Applications = &osseed.Applications{Version: "1", Applications: []osseed.Application{{Name: "operations-center"}}}
	values["output"] = []string{"second.img"}

	err = media.Run(t.Context(), in, values)
	if !errors.Is(err, op.ErrRefused) || !strings.Contains(err.Error(), "operations-center") {
		t.Fatalf("media with a second primary application = %v, want ErrRefused naming it", err)
	}

	_, err = os.Lstat("second.img")
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("media with a second primary application left second.img, %v, want no file", err)
	}
}

// throughTheCLI runs virga incusos media node-1 with args to image and returns the image's incus seed, o's upstream standing in for the real one.
func throughTheCLI(t *testing.T, o incusos.MediaOptions, image string, args ...string) []byte {
	t.Helper()

	upstream, err := url.Parse(o.Store.Upstream)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	saved := http.DefaultTransport
	http.DefaultTransport = roundTrip(func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		r.URL.Scheme, r.URL.Host, r.URL.Path = upstream.Scheme, upstream.Host, strings.TrimPrefix(r.URL.Path, "/os")

		return saved.RoundTrip(r)
	})

	defer func() { http.DefaultTransport = saved }()

	var stdout, stderr bytes.Buffer

	c := cli.Config{Modules: []module.Module{incusos.Module{}}, Topology: o.Topology}
	line := append([]string{"incusos", "media", "node-1", "--architecture", "x86_64", "--output", image}, args...)

	code := cli.Run(t.Context(), c, line, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("%v = %d, %s", line, code, stderr.String())
	}

	return seedOf(t, image, "incus.yaml")
}

func TestMediaTakesTheRemotesCertificate(t *testing.T) {
	o := mediaOptions(t, "esp", "seed-data")
	conf := t.TempDir()

	t.Setenv("INCUS_CONF", conf)
	t.Setenv("INCUS_GLOBAL_CONF", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	err := os.Mkdir(filepath.Join(conf, "clientcerts"), 0o700)
	if err != nil {
		t.Fatalf("Mkdir: %v", err)
	}

	files := map[string]string{
		"config.yml":           "remotes:\n  home:\n    addr: https://home.invalid:8443\n  lab:\n    addr: https://lab.invalid:8443\n",
		"client.crt":           "PEM of the client",
		"client.key":           "KEY of the client",
		"clientcerts/home.crt": "PEM of home",
		"clientcerts/home.key": "KEY of home",
	}

	for name, content := range files {
		err = os.WriteFile(filepath.Join(conf, name), []byte(content), 0o600)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}

	runs := []struct {
		image string
		args  []string
		want  string // the certificate the node trusts
	}{
		{"home.img", []string{"--remote", "home"}, "PEM of home"},
		{"lab.img", []string{"--remote", "lab"}, "PEM of the client"},
		{"own.img", nil, "PEM of the client"},
	}

	for _, r := range runs {
		var seeded osseed.Incus

		data := throughTheCLI(t, o, r.image, r.args...)

		err = yaml.Unmarshal(data, &seeded)
		if err != nil || seeded.Preseed == nil || len(seeded.Preseed.Certificates) != 1 || seeded.Preseed.Certificates[0].Certificate != r.want {
			t.Fatalf("%s: incus.yaml is %s, %v, want it to trust %q alone", r.image, data, err, r.want)
		}

		if bytes.Contains(data, []byte("KEY of")) {
			t.Fatalf("%s: incus.yaml is %s, want no key in it", r.image, data)
		}
	}
}

// indented are the lines of text from the one that starts with first on that are indented as code is, without their indent.
func indented(t *testing.T, text, first string) string {
	t.Helper()

	const indent = "    "

	_, rest, found := strings.Cut(text, "\n"+indent+first)
	if !found {
		t.Fatalf("no example that starts with %q in:\n%s", first, text)
	}

	lines := []string{first}

	for i, line := range strings.Split(rest, "\n") {
		switch {
		case i == 0:
			lines[0] += line
		case line == "" || strings.HasPrefix(line, indent):
			lines = append(lines, strings.TrimPrefix(line, indent))
		default:
			return strings.Join(lines, "\n")
		}
	}

	return strings.Join(lines, "\n")
}

// mediaHelp is the description of virga incusos media.
func mediaHelp() string {
	return incusos.Module{}.Locals()[0].Description
}

func TestMediaHelpExampleIsATopology(t *testing.T) {
	top, err := topology.Parse([]byte("name: home\n" + indented(t, mediaHelp(), "nodes:")))
	if err != nil {
		t.Fatalf("Parse(the example) = %v", err)
	}

	files, err := seed.Real(top, "node-1", "PEM", module.Seeds{})
	if err != nil {
		t.Fatalf("Real(the example) = %v", err)
	}

	for _, name := range []string{"install.yaml", "network.yaml", "services.yaml"} {
		if len(files[name]) == 0 {
			t.Errorf("the example gives no %s, only %v", name, slices.Sorted(maps.Keys(files)))
		}
	}
}

func TestMediaHelpListsTheHardware(t *testing.T) {
	hardware := reflect.TypeFor[topology.Hardware]()

	for i := range hardware.NumField() {
		name, _, _ := strings.Cut(hardware.Field(i).Tag.Get("yaml"), ",")
		if !strings.Contains(mediaHelp(), "\n  "+name+" ") {
			t.Errorf("the help of media doesn't list hardware.%s:\n%s", name, mediaHelp())
		}
	}
}
