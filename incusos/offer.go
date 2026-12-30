package incusos

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/lxc/incus-os/incus-osd/api/images"

	"hosaka.cc/virga/internal/release"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// imagesProvider is the provider that reads its updates from an images server's signed index.
const imagesProvider = "images"

// satellitePackage is the package of LINSTOR's satellite in linstorApplication.
const satellitePackage = "linstor-satellite"

// upstreamProxy picks the proxy a real cluster's index is read through, which tests replace.
var upstreamProxy = http.ProxyFromEnvironment

// indexRoot is the certificate the index of a real cluster or an install image has to be signed under, which tests replace.
var indexRoot = release.Root

// ObserveOffers reads what the images servers of the nodes offer, and sets the
// Offers of the [State] in c. An observation of the cluster doesn't read them.
// [Update] calls ObserveOffers before it builds its plan, and the statuses of
// incusos and linstor call it before they print. It changes nothing.
//
// It asks each server that a node with the provider "images" names for its
// index, once for each server. If a member has the application incus-linstor,
// it also asks for the version of the LINSTOR satellite in the offered release.
// These are GET requests from the machine that runs Virga to the server. The
// read of an index has [module.RequestTimeout], and so has the read of a
// version. On a real cluster the requests go through the proxy that the
// environment variables name, and the index must have a valid signature. On a
// virtual cluster they go to the server without a proxy. ObserveOffers leaves
// out a node that isn't a member of a formed real cluster.
//
// A failed read is not an error. The [Offer] then has the reason in its Unread
// or its SatelliteUnread. ObserveOffers returns an error only when ctx ended.
func ObserveOffers(ctx context.Context, t *module.Target, c *model.Cluster) error {
	s := From(c)
	s.Offers = readOffers(ctx, t, c, withSay(c, s.Nodes))

	return ctx.Err()
}

// readOffers is what the images providers of the nodes read offer on each channel those nodes follow, by server URL, then channel, with LINSTOR's version in the release where a member of c among them runs its satellite. Each server's index is read once, within RequestTimeout. The index is signed, so the read presents no certificate and pins nothing.
func readOffers(ctx context.Context, t *module.Target, c *model.Cluster, nodes map[string]Node) []Offer {
	channels := map[string][]string{} // by server URL
	satellites := map[Offer]string{}  // the architecture of a member that runs the satellite, by its server URL and channel

	for name, n := range nodes {
		if n.Unread != "" || n.Provider.Name != imagesProvider {
			continue
		}

		url := serverURL(n)
		channels[url] = append(channels[url], n.Update.Channel)

		_, member := c.Members[name]
		_, runs := n.Applications[linstorApplication]

		if member && runs {
			satellites[Offer{ServerURL: url, Channel: n.Update.Channel}] = c.Members[name].Architecture
		}
	}

	var transport http.RoundTripper = direct()
	if !t.Virtual {
		transport = proxied()
	}

	if t.Wrap != nil {
		transport = t.Wrap(transport)
	}

	client := &http.Client{Transport: transport}

	var offers []Offer

	for _, url := range slices.Sorted(maps.Keys(channels)) {
		idx, err := readIndex(ctx, t, client, url)

		slices.Sort(channels[url])

		for _, channel := range slices.Compact(channels[url]) {
			o := Offer{ServerURL: url, Channel: channel}
			architecture, runs := satellites[o]

			if err != nil {
				o.Unread = err.Error()
			} else {
				o.Release, _ = idx.Newest(channel)
			}

			if runs && o.Release != "" {
				o.Satellite, o.SatelliteUnread = readSatellite(ctx, client, idx, url, o.Release, architecture)
			}

			offers = append(offers, o)
		}
	}

	return offers
}

// readSatellite is the version of LINSTOR's satellite in version of the images server at url, read within RequestTimeout, or why it couldn't be.
func readSatellite(ctx context.Context, client *http.Client, idx *release.Index, url, version, architecture string) (satellite, unread string) {
	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	debian, err := idx.ReadPackage(ctx, client, url, version, architecture, images.UpdateFileComponentIncusLinstor, satellitePackage)
	if err != nil {
		return "", err.Error()
	}

	return upstreamVersion(debian), ""
}

// upstreamVersion is the Debian version without its epoch and revision, 1.36.0 of 2:1.36.0-1.
func upstreamVersion(debian string) string {
	_, version, found := strings.Cut(debian, ":")
	if !found {
		version = debian
	}

	at := strings.LastIndex(version, "-")
	if at < 0 {
		return version
	}

	return version[:at]
}

// Offered returns what the provider of the members of c offers on their
// channel: the newest release there, or why the release couldn't be read. It
// takes the server and the channel from the first member, by name, that was
// read, and it looks them up in the Offers of the [State].
//
// It returns false when no member was read, and when the State has no offer for
// that server and channel. Only [Update] and the statuses of incusos and linstor
// read the offers into their model, with [ObserveOffers]. So Offered returns
// false on every other model.
func Offered(c *model.Cluster) (Offer, bool) {
	read := membersRead(c)
	if len(read) == 0 {
		return Offer{}, false
	}

	s := From(c)
	n := s.Nodes[read[0]]

	at := slices.IndexFunc(s.Offers, func(o Offer) bool { return o.ServerURL == serverURL(n) && o.Channel == n.Update.Channel })
	if at < 0 {
		return Offer{}, false
	}

	return s.Offers[at], true
}

// direct is the default transport without a proxy, since a virtual cluster's mirror is on the host's bridge.
func direct() *http.Transport {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return &http.Transport{}
	}

	transport := base.Clone()
	transport.Proxy = nil

	return transport
}

// proxied is the default transport through upstreamProxy, since this machine may reach a real cluster's images server only by a proxy.
func proxied() *http.Transport {
	transport := direct()
	transport.Proxy = upstreamProxy

	return transport
}

// readIndex reads the index of the images server at url within RequestTimeout. A real cluster's has to be signed under indexRoot, a virtual one's is left to the nodes to verify.
func readIndex(ctx context.Context, t *module.Target, client *http.Client, url string) (*release.Index, error) {
	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	if t.Virtual {
		return release.ReadIndex(ctx, client, url)
	}

	return release.ReadVerifiedIndex(ctx, client, url, indexRoot())
}

// serverURL is the server the node's provider names, release.Upstream for an images provider that names none.
func serverURL(n Node) string {
	url := n.Provider.Config["server_url"]
	if url == "" && n.Provider.Name == imagesProvider {
		// incus-osd's images provider falls back to the same server, internal/providers/provider_images.go at f64ffc4.
		return release.Upstream
	}

	return url
}
