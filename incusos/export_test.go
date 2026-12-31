package incusos

import (
	"crypto/x509"
	"net/http"
	"net/url"
	"reflect"
	"testing"
	"time"
)

// ShortenReboot sets rebootDeadline for the test.
func ShortenReboot(t *testing.T, deadline time.Duration) {
	t.Helper()

	saved := rebootDeadline
	rebootDeadline = deadline

	t.Cleanup(func() {
		rebootDeadline = saved
	})
}

// UpToDate is upToDate, whether an update has nothing to do.
var UpToDate = upToDate

// ShortenMemberRetry sets how long a change of a member's state waits before it asks the cluster again, for the test.
func ShortenMemberRetry(t *testing.T, retry time.Duration) {
	t.Helper()

	saved := memberRetry
	memberRetry = retry

	t.Cleanup(func() {
		memberRetry = saved
	})
}

// ShortenWipe sets how long the wipe of a drive may take, for the test.
func ShortenWipe(t *testing.T, timeout time.Duration) {
	t.Helper()

	saved := wipeTimeout
	wipeTimeout = timeout

	t.Cleanup(func() {
		wipeTimeout = saved
	})
}

// SetUpstreamProxy sets the proxy a real cluster's index is read through, for the test.
func SetUpstreamProxy(t *testing.T, address string) {
	t.Helper()

	proxy, err := url.Parse(address)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	saved := upstreamProxy
	upstreamProxy = http.ProxyURL(proxy)

	t.Cleanup(func() {
		upstreamProxy = saved
	})
}

// SetRoot sets the root a real cluster's index has to be signed under, for the test.
func SetRoot(t *testing.T, root *x509.Certificate) {
	t.Helper()

	saved := indexRoot
	indexRoot = func() *x509.Certificate { return root }

	t.Cleanup(func() {
		indexRoot = saved
	})
}

// EachMember is eachMember, which holds when the members were read and its check holds of each.
var EachMember = eachMember

// EndpointOf is where a node's IncusOS API is reached.
var EndpointOf = endpoint

// Field is one row of the table of the fields.
type Field struct {
	Path               string
	Secret, InHardware bool
}

// Fields are the rows of the table of the fields.
func Fields() []Field {
	var all []Field
	for _, f := range fields {
		all = append(all, Field{Path: f.path, Secret: f.secret, InHardware: f.place == inHardware})
	}

	return all
}

// Differs reports whether v is another value than a field with the value plain after a plain install has.
func Differs(plain, v any) bool {
	return field{plain: plain}.differs(reflect.ValueOf(v))
}
