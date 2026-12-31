package incusos

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"reflect"
	"slices"
	"strings"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	osseed "github.com/lxc/incus-os/incus-osd/api/seed"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/topology"
)

// LeftOut is the value that a secret field has in the [topology.Hardware] that
// [ReadHardware] returns. virga init writes it into the topology in place of
// the secret.
const LeftOut = "left-out-by-virga-init"

// Hardware is what [ReadHardware] returns for one node.
type Hardware struct {
	// Seeds is the configuration of the node as the hardware of a topology.
	// It holds no secret, because each secret has the value LeftOut.
	Seeds topology.Hardware

	// LeftOut has the path of each field that has the value LeftOut in
	// Seeds, such as "network.wireguard[0].private_key".
	LeftOut []string

	// Outside has the path of each value of the node that Seeds has no
	// place for and that differs from a plain install of IncusOS, such as
	// "logging.syslog.address". It has no value, because some of these
	// fields are secret.
	Outside []string
}

// beside is the configuration that ReadHardware reads and that a topology.Hardware has no place for, by the paths of the table.
type beside struct {
	Services struct {
		Linstor *osapi.ServiceLinstorConfig `json:"linstor"`
		Ceph    *osapi.ServiceCephConfig    `json:"ceph"`
	} `json:"services"`
	Logging          osapi.SystemLoggingConfig          `json:"logging"`
	Security         osapi.SystemSecurityConfig         `json:"security"`
	Kernel           osapi.SystemKernelConfig           `json:"kernel"`
	Power            osapi.SystemPowerConfig            `json:"power"`
	FallbackListener osapi.SystemFallbackListenerConfig `json:"fallback_listener"`
	Storage          osapi.SystemStorageConfig          `json:"storage"`
}

// ReadHardware reads the configuration of node from its IncusOS API and returns
// it as the hardware of a topology, without the secrets. It sends only GET
// requests, by the routes that [NodeClient] finds in c, and it doesn't change
// c. t is the target of the cluster.
//
// The Seeds of the result have these parts:
//
//   - Install has the id of the drive that the node boots from, and nothing
//     else. IncusOS doesn't keep the other values of that seed.
//   - Network, Update and Provider are the configuration of the node.
//   - Services has each service that the node lists and that a seed can set.
//   - Applications has the installed applications without incus and without
//     those in skip. Put into skip the applications that a loaded module adds
//     to the seeds itself.
//
// A secret field that isn't empty has the value [LeftOut]. The same goes for a
// key of the provider's configuration that this package doesn't know, and for
// each text that has an @, such as a URL that names a user.
//
// Outside of the result doesn't name that the LINSTOR service is on when skip
// has incus-linstor, because the linstor module then turns the service on.
//
// ReadHardware returns an error when a request fails and when IncusOS marks no
// drive as the boot drive. The error names the node, the request and the kind
// of failure, with the HTTP status when an error answer came back. It quotes
// nothing else of an answer, because an answer can hold a secret.
//
// It also returns an error when a key of a map has an @, such as a proxy server
// whose name is a URL with a password. A key is a part of Seeds and of the
// paths, so it can't be left out as a value can. The error names the node and
// the path of the map, and not the key.
func ReadHardware(ctx context.Context, t *module.Target, c *model.Cluster, node string, skip []string) (Hardware, error) {
	client, err := NodeClient(t.To(c, node), c, node)
	if err != nil {
		return Hardware{}, fmt.Errorf("node %s: %w", node, err)
	}

	seeds, others, err := configurationReader{client: client, node: node}.read(ctx, skip)
	if err != nil {
		return Hardware{}, err
	}

	for _, part := range []reflect.Value{reflect.ValueOf(&seeds), reflect.ValueOf(&others)} {
		at := mapWithSecretKey(value{Value: part})
		if at != "" {
			return Hardware{}, fmt.Errorf("node %s: a key in %s has an @, so it can hold a password, and Virga would write it down. Change that key on the node, and run this again", node, at)
		}
	}

	leaveSecretsOut(&seeds)

	return Hardware{Seeds: seeds, LeftOut: LeftOutIn(seeds), Outside: outsideHardware(others, skip)}, nil
}

// LeftOutIn returns the path of each field of h that has the value [LeftOut],
// such as "provider.config.token". It returns nil when h has none. It doesn't
// change h.
func LeftOutIn(h topology.Hardware) []string {
	var paths []string

	value{Value: reflect.ValueOf(&h)}.walk(func(v value) {
		v.texts(func(text value) {
			if text.String() == LeftOut {
				paths = append(paths, text.path)
			}
		})
	})

	return paths
}

// mapWithSecretKey is the path of the first map under v that has a key with an @, "" when none has. An outer map comes before the maps in it, so no such key is in the path.
func mapWithSecretKey(v value) string {
	var at string

	v.walk(func(part value) {
		if at == "" && part.Kind() == reflect.Map && slices.ContainsFunc(part.MapKeys(), func(key reflect.Value) bool { return strings.Contains(key.String(), "@") }) {
			at = part.path
		}
	})

	return at
}

// leaveSecretsOut gives each secret of h that isn't empty the value LeftOut.
func leaveSecretsOut(h *topology.Hardware) {
	value{Value: reflect.ValueOf(h)}.walk(func(v value) {
		f, listed := rows[v.row]

		v.texts(func(text value) {
			if text.String() != "" && (!listed || f.secret || strings.Contains(text.String(), "@")) {
				text.SetString(LeftOut)
			}
		})
	})
}

// outsideHardware are the paths of the values of b that differ from a plain install, without the enabled of the LINSTOR service when skip has its application, since the linstor module then sets it.
func outsideHardware(b beside, skip []string) []string {
	var paths []string

	value{Value: reflect.ValueOf(&b)}.walk(func(v value) {
		f := rows[v.row]
		setByModule := v.row == "services.linstor.enabled" && slices.Contains(skip, linstorApplication)

		if v.Kind() != reflect.Map && f.place != unnamed && f.differs(v.Value) && !setByModule {
			paths = append(paths, v.path)
		}
	})

	return paths
}

// configurationReader reads the configuration of one node. An answer can hold a secret, so no error of it wraps or quotes what the client or the decoder said.
type configurationReader struct {
	client *Client
	node   string
}

// read reads the node's seeds, with their secrets, and the configuration beside them.
func (r configurationReader) read(ctx context.Context, skip []string) (topology.Hardware, beside, error) {
	var (
		others   beside
		network  osseed.Network
		update   osseed.Update
		provider osseed.Provider
	)

	for _, part := range []struct {
		at  string
		out any
	}{
		{"/1.0/system/network", &network.SystemNetworkConfig},
		{"/1.0/system/update", &update.SystemUpdateConfig},
		{"/1.0/system/provider", &provider.SystemProviderConfig},
		{"/1.0/system/logging", &others.Logging},
		{"/1.0/system/security", &others.Security},
		{"/1.0/system/kernel", &others.Kernel},
		{"/1.0/system/power", &others.Power},
		{"/1.0/system/fallback-listener", &others.FallbackListener},
	} {
		err := r.config(ctx, part.at, part.out)
		if err != nil {
			return topology.Hardware{}, beside{}, err
		}
	}

	install, err := r.storage(ctx, &others.Storage)
	if err != nil {
		return topology.Hardware{}, beside{}, err
	}

	services, err := r.services(ctx, &others)
	if err != nil {
		return topology.Hardware{}, beside{}, err
	}

	applications, err := r.applications(ctx, skip)
	if err != nil {
		return topology.Hardware{}, beside{}, err
	}

	return topology.Hardware{
		Install:      install,
		Network:      &network,
		Update:       &update,
		Provider:     &provider,
		Services:     services,
		Applications: applications,
	}, others, nil
}

// storage reads the storage configuration into config, and is the seed that installs on the drive the node boots from.
func (r configurationReader) storage(ctx context.Context, config *osapi.SystemStorageConfig) (*osseed.Install, error) {
	const at = "/1.0/system/storage"

	var storage osapi.SystemStorage

	err := r.get(ctx, at, &storage)
	if err != nil {
		return nil, err
	}

	*config = storage.Config

	boot := slices.IndexFunc(storage.State.Drives, func(d osapi.SystemStorageDrive) bool { return d.Boot })
	if boot < 0 {
		return nil, r.failed(at, "IncusOS marks no drive as the boot drive")
	}

	// The drive has no bus here: the storage state's is smartctl's device type, which the installer doesn't match a seed's with.
	id := strings.TrimPrefix(storage.State.Drives[boot].ID, driveIDs)

	return &osseed.Install{Target: &osseed.InstallTarget{ID: id}}, nil
}

// services reads each service that the node lists, into the seed or else into others.
func (r configurationReader) services(ctx context.Context, others *beside) (*osseed.Services, error) {
	const at = "/1.0/services"

	listed, err := r.names(ctx, at)
	if err != nil {
		return nil, err
	}

	seed := &osseed.Services{}

	for _, service := range []struct {
		name string
		out  any
	}{
		{"iscsi", &seed.ISCSI},
		{"lvm", &seed.LVM},
		{"multipath", &seed.Multipath},
		{"netbird", &seed.Netbird},
		{"nvme", &seed.NVME},
		{"ovn", &seed.OVN},
		{"tailscale", &seed.Tailscale},
		{"usbip", &seed.USBIP},
		{"linstor", &others.Services.Linstor},
		{"ceph", &others.Services.Ceph},
	} {
		if !slices.Contains(listed, service.name) {
			continue
		}

		err := r.config(ctx, at+"/"+service.name, service.out)
		if err != nil {
			return nil, err
		}
	}

	return seed, nil
}

// applications is the seed of the installed applications without incus and those in skip.
func (r configurationReader) applications(ctx context.Context, skip []string) (*osseed.Applications, error) {
	names, err := r.names(ctx, "/1.0/applications")
	if err != nil {
		return nil, err
	}

	seed := &osseed.Applications{Applications: []osseed.Application{}}

	for _, name := range names {
		if name != "incus" && !slices.Contains(skip, name) {
			seed.Applications = append(seed.Applications, osseed.Application{Name: name})
		}
	}

	return seed, nil
}

// names are the names in the list of URLs at at, sorted.
func (r configurationReader) names(ctx context.Context, at string) ([]string, error) {
	var urls []string

	err := r.get(ctx, at, &urls)
	if err != nil {
		return nil, err
	}

	var names []string
	for _, u := range urls {
		names = append(names, path.Base(u))
	}

	slices.Sort(names)

	return names, nil
}

// config reads the config of the answer at at into out.
func (r configurationReader) config(ctx context.Context, at string, out any) error {
	var answer struct {
		Config json.RawMessage `json:"config"`
	}

	err := r.get(ctx, at, &answer)
	if err != nil {
		return err
	}

	return r.decode(at, answer.Config, out)
}

// get reads the answer at at into out.
func (r configurationReader) get(ctx context.Context, at string, out any) error {
	bounded, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	var answer json.RawMessage

	err := r.client.Get(bounded, at, &answer)
	if err == nil {
		return r.decode(at, answer, out)
	}

	refused, hasStatus := errors.AsType[withStatus](err)
	_, silent := errors.AsType[noRoute](err)
	_, broken := errors.AsType[*json.SyntaxError](err)
	_, misfit := errors.AsType[*json.UnmarshalTypeError](err)

	switch {
	case ctx.Err() != nil:
		return fmt.Errorf("node %s: GET %s: %w", r.node, at, ctx.Err())
	case hasStatus && refused.status >= http.StatusMultipleChoices:
		return r.failed(at, fmt.Sprintf("the answer has the HTTP status %d", refused.status))
	case plan.IsFinal(err):
		return r.failed(at, "the node answered with an error")
	case silent:
		return r.failed(at, "no route answered")
	case broken, misfit:
		return r.failed(at, "the answer doesn't decode")
	default:
		return r.failed(at, "no whole answer came back")
	}
}

// decode decodes data, of the answer at at, into out. An answer that lacks data doesn't decode.
func (r configurationReader) decode(at string, data json.RawMessage, out any) error {
	err := json.Unmarshal(data, out)
	if err != nil || string(data) == "null" {
		return r.failed(at, "the answer doesn't decode")
	}

	return nil
}

// failed is the error of the request at at, where why is a text of Virga's own.
func (r configurationReader) failed(at, why string) error {
	return fmt.Errorf("node %s: GET %s: %s", r.node, at, why)
}
