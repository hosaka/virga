package incusos

import (
	"context"
	"maps"
	"net/http"
	"slices"

	"hosaka.cc/virga/module"
	"hosaka.cc/virga/release"
)

// imagesProvider is the provider that reads its updates from an images server's signed index.
const imagesProvider = "images"

// readOffers is what the images providers of the nodes read offer on each channel those nodes follow, by server URL, then channel. Each server's index is read once, within RequestTimeout. The index is signed, so the read presents no certificate and pins nothing.
func readOffers(ctx context.Context, t *module.Target, nodes map[string]Node) []Offer {
	channels := map[string][]string{} // by server URL

	for _, n := range nodes {
		url := n.Provider.Config["server_url"]
		if n.Unread == "" && n.Provider.Name == imagesProvider && url != "" {
			channels[url] = append(channels[url], n.Update.Channel)
		}
	}

	transport := http.DefaultTransport
	if t.Wrap != nil {
		transport = t.Wrap(transport)
	}

	client := &http.Client{Transport: transport}

	var offers []Offer

	for _, url := range slices.Sorted(maps.Keys(channels)) {
		idx, err := readIndex(ctx, client, url)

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

// readIndex reads the index of the images server at url within RequestTimeout.
func readIndex(ctx context.Context, client *http.Client, url string) (*release.Index, error) {
	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	return release.ReadIndex(ctx, client, url)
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
