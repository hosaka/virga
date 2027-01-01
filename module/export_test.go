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

// Silenced is next behind a silence of its own, as one observation has it.
func Silenced(next http.RoundTripper) http.RoundTripper {
	return newSilence().wrap(next)
}

// NoteAnswered has the server at address, a URL, as the one that answered target last.
func NoteAnswered(target *Target, address string) {
	target.answered = &answered{}
	target.answered.note(address)
}
