package incusos_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	osapi "github.com/lxc/incus-os/incus-osd/api"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/topology"
)

// providerConfig is the one map whose keys the table lists one by one.
const providerConfig = "provider.config."

// configurations are IncusOS's types that ReadHardware reads, by their path in the table.
var configurations = map[string]reflect.Type{
	"":                  reflect.TypeFor[topology.Hardware](),
	"services.linstor":  reflect.TypeFor[osapi.ServiceLinstorConfig](),
	"services.ceph":     reflect.TypeFor[osapi.ServiceCephConfig](),
	"logging":           reflect.TypeFor[osapi.SystemLoggingConfig](),
	"security":          reflect.TypeFor[osapi.SystemSecurityConfig](),
	"kernel":            reflect.TypeFor[osapi.SystemKernelConfig](),
	"power":             reflect.TypeFor[osapi.SystemPowerConfig](),
	"fallback_listener": reflect.TypeFor[osapi.SystemFallbackListenerConfig](),
	"storage":           reflect.TypeFor[osapi.SystemStorageConfig](),
}

// typePaths are the paths of the fields of typ that have no fields of their own, under path.
func typePaths(t *testing.T, typ reflect.Type, path string) []string {
	t.Helper()

	// The table has the pools as a whole, since the drives and the sections of a topology describe them.
	if path == "storage.pools" {
		return []string{path}
	}

	switch typ.Kind() {
	case reflect.Pointer:
		return typePaths(t, typ.Elem(), path)
	case reflect.Map:
		return typePaths(t, typ.Elem(), path+".*")
	case reflect.Slice:
		element := typePaths(t, typ.Elem(), path+"[]")
		if slices.Equal(element, []string{path + "[]"}) {
			return []string{path}
		}

		return element
	case reflect.Struct:
		var paths []string

		for field := range typ.Fields() {
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")

			switch {
			case field.Anonymous && name == "":
				paths = append(paths, typePaths(t, field.Type, path)...)
			case name == "":
				t.Fatalf("%s.%s has no name in JSON", typ, field.Name)
			default:
				paths = append(paths, typePaths(t, field.Type, strings.TrimPrefix(path+"."+name, "."))...)
			}
		}

		return paths
	case reflect.String, reflect.Bool, reflect.Int, reflect.Uint64:
		return []string{path}
	default:
		t.Fatalf("%s is a %s, which the read of the hardware doesn't walk", path, typ.Kind())

		return nil
	}
}

// typeFields are the paths of the fields that IncusOS's types have, and whether each is in hardware.
func typeFields(t *testing.T) map[string]bool {
	t.Helper()

	paths := map[string]bool{}

	for path, typ := range configurations {
		for _, p := range typePaths(t, typ, path) {
			paths[p] = path == ""
		}
	}

	return paths
}

func TestEveryFieldIsInTheTable(t *testing.T) {
	inTypes := typeFields(t)

	table := map[string]bool{}

	var wrong []string

	for _, f := range incusos.Fields() {
		_, twice := table[f.Path]
		table[f.Path] = f.InHardware

		inHardware, known := inTypes[f.Path]
		if strings.HasPrefix(f.Path, providerConfig) {
			inHardware, known = true, true
		}

		if twice || !known || inHardware != f.InHardware {
			wrong = append(wrong, f.Path)
		}
	}

	var lacking []string

	for path := range inTypes {
		_, listed := table[path]
		if !listed && path != providerConfig+"*" {
			lacking = append(lacking, path)
		}
	}

	slices.Sort(lacking)

	if len(lacking) > 0 {
		t.Errorf("the table lacks %d fields:\n%s", len(lacking), strings.Join(lacking, "\n"))
	}

	if len(wrong) > 0 {
		t.Errorf("the table has %d rows that no type has, that are there twice or that have the wrong place:\n%s", len(wrong), strings.Join(wrong, "\n"))
	}
}

func TestTheTableMarksTheSecrets(t *testing.T) {
	var got []string

	for _, f := range incusos.Fields() {
		if f.Secret {
			got = append(got, f.Path)
		}
	}

	want := []string{
		"network.bonds[].ethernet.wakeonlan_password",
		"network.interfaces[].ethernet.wakeonlan_password",
		"network.proxy.servers.*.password",
		"network.wireguard[].peers[].preshared_key",
		"network.wireguard[].private_key",
		"provider.config.server_token",
		"provider.config.token",
		"services.netbird.setup_key",
		"services.ovn.tls_client_key",
		"services.tailscale.auth_key",
		"logging.journal_upload.tls_client_key",
		"security.encryption_recovery_keys",
		"services.ceph.clusters.*.keyrings.*.key",
		"services.linstor.tls_server_key",
	}

	if !slices.Equal(got, want) {
		t.Fatalf("the table marks\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestAPlainValueDoesNotDiffer(t *testing.T) {
	for _, tc := range []struct {
		name     string
		plain, v any
		want     bool
	}{
		{name: "an empty text", v: ""},
		{name: "a text", v: "10.0.0.1:514", want: true},
		{name: "an empty list", v: []string{}},
		{name: "a list", v: []string{"nouveau"}, want: true},
		{name: "false", v: false},
		{name: "the plain text", plain: "0 4 * * 0", v: "0 4 * * 0"},
		{name: "another text", plain: "0 4 * * 0", v: "0 5 * * 0", want: true},
		{name: "no text where the plain one isn't empty", plain: "0 4 * * 0", v: "", want: true},
	} {
		got := incusos.Differs(tc.plain, tc.v)
		if got != tc.want {
			t.Errorf("%s: differs is %t, want %t", tc.name, got, tc.want)
		}
	}
}
