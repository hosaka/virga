//go:build system

package media

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/internal/install"
	"hosaka.cc/virga/internal/release"
	"hosaka.cc/virga/internal/substrate"
	"hosaka.cc/virga/module"
	public "hosaka.cc/virga/release"
	"hosaka.cc/virga/test/suite"
	"hosaka.cc/virga/topology"
)

const (
	mediaMAC = "02:76:67:00:00:01"

	// mediaReadyBound is how long the installed node may take from its first boot to ready.
	mediaReadyBound = 10 * time.Minute
)

// mediaTopology is a real cluster of the one node, with its name, its address, the gateway, its MAC and its address with the prefix to fill in.
const mediaTopology = `
name: %s
domain: virga.test
nodes:
  - name: node-1
    address: %s
    hardware:
      install:
        version: "1"
        target:
          id: scsi-0QEMU_QEMU_HARDDISK_incus_root
      network:
        version: "1"
        dns:
          nameservers: [%[3]s]
        interfaces:
          - name: uplink
            hwaddr: "%[4]s"
            addresses: [%[5]s]
            routes:
              - to: 0.0.0.0/0
                via: %[3]s
            roles: [management, cluster, instances]
`

// mediaTest is the machine TestInstallFromMedia's steps share, each working on what the ones before it left.
type mediaTest struct {
	name     string
	dir      string // holds the image
	settings env.Settings
	project  *substrate.Project
	bridge   substrate.Bridge
	node     *substrate.Machine
	address  netip.Prefix // node's, by its network seed
	release  string
	image    string
	cert     string // the certificate the image's node trusts, PEM
	key      string
}

func TestInstallFromMedia(t *testing.T) {
	m := &mediaTest{name: suite.Name(t), settings: suite.Settings(t), dir: besideStore(t)}

	suite.RunSteps(t, []suite.Step{
		{Name: "machine", Run: m.machine},
		{Name: "media", Run: m.media},
		{Name: "install", Run: m.install},
		{Name: "ready", Run: m.ready},
	})
}

// besideStore is a new directory on the release store's file system, removed when the test ends. An image takes gigabytes, which a tmpfs would take from the machines' memory.
func besideStore(t *testing.T) string {
	t.Helper()

	parent := filepath.Dir(release.DefaultDir())

	err := os.MkdirAll(parent, 0o755)
	if err != nil {
		t.Fatal(err)
	}

	dir, err := os.MkdirTemp(parent, "test-media-")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		err := os.RemoveAll(dir)
		if err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})

	return dir
}

// machine creates node-1, stopped and empty, on a bridge of its own.
func (m *mediaTest) machine(t *testing.T) {
	h := suite.Host(t)

	var err error

	m.settings.Pool, _, err = h.EnsurePool(m.settings.Pool)
	if err != nil {
		t.Fatalf("EnsurePool: %v", err)
	}

	m.project, err = h.CreateProject("virga-"+m.name, nil)
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	err = h.ClaimSubnet(func(subnet netip.Prefix) error {
		m.bridge = suite.BridgeIn("vg-"+strings.TrimPrefix(m.name, "sys-"), subnet)

		return m.project.CreateBridge(m.bridge)
	})
	if err != nil {
		t.Fatalf("CreateBridge: %v", err)
	}

	// Below the DHCP range.
	m.address = netip.PrefixFrom(m.bridge.Gateway.Addr().Next(), m.bridge.Gateway.Bits())

	m.node, err = m.project.CreateMachine(substrate.MachineSpec{
		Name:       "node-1",
		CPU:        2,
		Memory:     "4GiB",
		SecureBoot: m.settings.SecureBoot,
		Pool:       m.settings.Pool,
		RootSize:   "50GiB",
		Bridge:     m.bridge.Name,
		MAC:        mediaMAC,
		Drives:     []substrate.DriveSpec{{Name: "data", Size: "4GiB"}},
	})
	if err != nil {
		t.Fatalf("CreateMachine: %v", err)
	}
}

func (m *mediaTest) media(t *testing.T) {
	top, err := topology.Parse(fmt.Appendf(nil, mediaTopology, m.name, m.address.Addr(), m.bridge.Gateway.Addr(), mediaMAC, m.address))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	m.release = suite.Release(t)

	m.cert, m.key = fake.ClientCertificate(t)

	m.image, err = incusos.Media(t.Context(), incusos.MediaOptions{
		Topology:          top,
		Node:              "node-1",
		Release:           m.release,
		Output:            filepath.Join(m.dir, "node-1.img"),
		Store:             (*public.Store)(suite.Store()),
		ClientCertificate: m.cert,
	})
	if err != nil {
		t.Fatalf("Media: %v", err)
	}
}

// install boots node-1 from the image as a disk, then from its own disk once IncusOS is on it.
func (m *mediaTest) install(t *testing.T) {
	image, err := os.Open(m.image)
	if err != nil {
		t.Fatal(err)
	}

	defer image.Close()

	err = m.project.ImportISO(m.settings.Pool, "media", image)
	if err != nil {
		t.Fatalf("ImportISO: %v", err)
	}

	// On nvme an ISO volume is a disk and no CD-ROM. The node takes it for writable, and each write to it fails.
	err = m.node.AttachDisk("media", m.settings.Pool, "media", "nvme", 10)
	if err != nil {
		t.Fatalf("AttachDisk: %v", err)
	}

	err = m.node.Start(t.Context())
	if err != nil {
		t.Fatalf("Start from the image: %v", err)
	}

	err = install.Installed(t.Context(), m.node)
	if err != nil {
		t.Fatalf("Installed: %v", err)
	}

	err = m.node.Stop(t.Context(), 2*time.Minute)
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}

	err = m.node.Detach("media")
	if err != nil {
		t.Fatalf("Detach: %v", err)
	}

	err = m.node.Start(t.Context())
	if err != nil {
		t.Fatalf("Start from its disk: %v", err)
	}
}

func (m *mediaTest) ready(t *testing.T) {
	var root struct {
		Environment struct {
			OSVersion     string `json:"os_version"`
			SystemIsReady bool   `json:"system_is_ready"`
		} `json:"environment"`
	}

	trusted := m.client(t, m.cert, m.key)
	deadline := time.Now().Add(mediaReadyBound)

	for !root.Environment.SystemIsReady {
		err := trusted.Get(t.Context(), "/1.0", &root)

		if time.Now().After(deadline) {
			journal, _ := m.node.Exec(t.Context(), "journalctl", "-b", "-u", "incus-osd", "-o", "cat", "-n", "20")
			t.Fatalf("node-1 isn't ready within %s, the last answer: %v. The incus-osd journal's last lines:\n%s", mediaReadyBound, err, journal)
		}

		time.Sleep(time.Second)
	}

	if root.Environment.OSVersion != m.release {
		t.Fatalf("node-1 runs IncusOS %s, want %s", root.Environment.OSVersion, m.release)
	}

	otherCert, otherKey := fake.ClientCertificate(t)

	err := m.client(t, otherCert, otherKey).Get(t.Context(), "/1.0", nil)
	if err == nil || !strings.Contains(err.Error(), "403 Forbidden") {
		t.Fatalf("GET /os/1.0 with a certificate the image doesn't name = %v, want 403 Forbidden", err)
	}
}

// client is a client of node-1's IncusOS API at its own address, presenting the certificate.
func (m *mediaTest) client(t *testing.T, cert, key string) *incusos.Client {
	t.Helper()

	target := &module.Target{Name: m.name, ClientCertificate: cert, ClientKey: key, Insecure: true}

	c, err := incusos.NewClient(target, incusos.Endpoint{Name: "node-1", Address: netip.AddrPortFrom(m.address.Addr(), 8443).String()})
	if err != nil {
		t.Fatal(err)
	}

	return c
}
