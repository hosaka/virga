package incusos

import (
	"context"
	"maps"
	"net/http"
	"slices"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/release"
)

// imagesProvider is the provider that reads its updates from an images server's signed index.
const imagesProvider = "images"

// upstreamProxy picks the proxy a real cluster's index is read through, which tests replace.
var upstreamProxy = http.ProxyFromEnvironment

// indexRoot is the certificate the index of a real cluster or an install image has to be signed under, which tests replace.
var indexRoot = release.Root

// observeOffers sets the offers of the module's part of c to what the images providers of its nodes offer. It fails only once ctx has ended, since an index that can't be read is an offer with the reason.
func observeOffers(ctx context.Context, t *module.Target, c *model.Cluster) error {
	s := From(c)
	s.Offers = readOffers(ctx, t, withSay(c, s.Nodes))

	return ctx.Err()
}

// readOffers is what the images providers of the nodes read offer on each channel those nodes follow, by server URL, then channel. Each server's index is read once, within RequestTimeout. The index is signed, so the read presents no certificate and pins nothing.
func readOffers(ctx context.Context, t *module.Target, nodes map[string]Node) []Offer {
	channels := map[string][]string{} // by server URL

	for _, n := range nodes {
		if n.Unread == "" && n.Provider.Name == imagesProvider {
			url := serverURL(n)
			channels[url] = append(channels[url], n.Update.Channel)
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

			if err != nil {
				o.Unread = err.Error()
			} else {
				o.Release, _ = idx.Newest(channel)
			}

			offers = append(offers, o)
		}
	}

	return offers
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
