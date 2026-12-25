package module

import (
	"net/http"
	"net/url"
	"testing"
)

// SetNodeProxy sends every request of an HTTPClient through the proxy at address, for the test.
func SetNodeProxy(t *testing.T, address string) {
	t.Helper()

	proxy, err := url.Parse(address)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	saved := nodeProxy
	nodeProxy = http.ProxyURL(proxy)

	t.Cleanup(func() { nodeProxy = saved })
}
