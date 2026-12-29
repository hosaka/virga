package env_test

import (
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/topology"
)

func TestBridgeName(t *testing.T) {
	a := env.BridgeName("a")
	if len(a) != 11 || !strings.HasPrefix(a, "vg-") {
		t.Fatalf("BridgeName(a) = %q", a)
	}

	if env.BridgeName("a") != a || env.BridgeName("b") == a {
		t.Fatalf("BridgeName isn't stable or doesn't differ: %q, %q", a, env.BridgeName("b"))
	}
}

func TestAddresses(t *testing.T) {
	e := &env.Env{Topology: topology.Reference(), Subnet: netip.MustParsePrefix("10.171.4.0/24")}

	if e.Gateway() != netip.MustParseAddr("10.171.4.1") {
		t.Fatalf("Gateway() = %s", e.Gateway())
	}

	if e.NodeAddress("node-1") != netip.MustParsePrefix("10.171.4.11/24") {
		t.Fatalf("NodeAddress(node-1) = %s", e.NodeAddress("node-1"))
	}

	if e.NodeAddress("node-3") != netip.MustParsePrefix("10.171.4.13/24") {
		t.Fatalf("NodeAddress(node-3) = %s", e.NodeAddress("node-3"))
	}
}

func TestMAC(t *testing.T) {
	pattern := regexp.MustCompile(`^02:76:67(:[0-9a-f]{2}){3}$`)
	e := &env.Env{ID: "0123456789abcdef", Topology: topology.Reference()}
	other := &env.Env{ID: "fedcba9876543210", Topology: topology.Reference()}

	mac := e.MAC("node-1")
	if !pattern.MatchString(mac) {
		t.Fatalf("MAC(node-1) = %q", mac)
	}

	if e.MAC("node-2") == mac || other.MAC("node-1") == mac {
		t.Fatalf("MACs don't differ per node and per ID")
	}
}

func TestSettingsFromEnv(t *testing.T) {
	t.Setenv("VIRGA_POOL", "")
	t.Setenv("VIRGA_SECUREBOOT", "")

	s, err := env.SettingsFromEnv()
	if err != nil || s != (env.Settings{}) {
		t.Fatalf("unset: %+v, %v", s, err)
	}

	t.Setenv("VIRGA_POOL", "p")
	t.Setenv("VIRGA_SECUREBOOT", "true")

	s, err = env.SettingsFromEnv()
	if err != nil || s != (env.Settings{Pool: "p", SecureBoot: true}) {
		t.Fatalf("set: %+v, %v", s, err)
	}

	t.Setenv("VIRGA_SECUREBOOT", "maybe")

	_, err = env.SettingsFromEnv()
	if err == nil || !strings.Contains(err.Error(), "VIRGA_SECUREBOOT") {
		t.Fatalf("maybe: %v, want an error naming VIRGA_SECUREBOOT", err)
	}
}

func TestSecureBootGiven(t *testing.T) {
	for value, want := range map[string]bool{"": false, "true": true, "false": true} {
		t.Setenv("VIRGA_SECUREBOOT", value)

		if env.SecureBootGiven() != want {
			t.Errorf("VIRGA_SECUREBOOT=%q: SecureBootGiven = %v, want %v", value, !want, want)
		}
	}
}

func TestTooManyNodes(t *testing.T) {
	top := topology.Reference()
	top.Nodes = nil

	for i := range 119 {
		top.Nodes = append(top.Nodes, topology.Node{Name: "n" + strconv.Itoa(i)})
	}

	err := env.CheckTopology(top)
	if err == nil || !strings.Contains(err.Error(), "118") {
		t.Fatalf("CheckTopology with 119 nodes = %v", err)
	}

	top.Nodes = top.Nodes[:118]

	err = env.CheckTopology(top)
	if err != nil {
		t.Fatalf("CheckTopology with 118 nodes: %v", err)
	}
}

func TestCheckNameRefusesLocal(t *testing.T) {
	err := env.CheckName("local")
	if err == nil || !strings.Contains(err.Error(), "can't be named local") {
		t.Fatalf("CheckName(local) = %v, want an error naming local", err)
	}

	err = env.CheckName("lab")
	if err != nil {
		t.Fatalf("CheckName(lab): %v", err)
	}

	// The name is refused before the host is reached, so the test needs none.
	_, err = env.Create(nil, env.Spec{Name: "local", Topology: topology.Reference(), Release: "test"})
	if err == nil || !strings.Contains(err.Error(), "can't be named local") {
		t.Fatalf("Create of an environment named local = %v, want an error naming local", err)
	}
}

func TestAnEnvironmentNamedImagesIsRefused(t *testing.T) {
	err := env.CheckName("images")
	if err == nil || !strings.Contains(err.Error(), "can't be named images") {
		t.Fatalf("CheckName(images) = %v, want an error naming images", err)
	}
}
