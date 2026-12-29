package layerkey

import (
	"testing"

	"hosaka.cc/virga/module"
)

// SetPackageOf makes of give the package of each module for the rest of the test.
func SetPackageOf(t *testing.T, of func(module.Module) string) {
	before := packageOf
	packageOf = of

	t.Cleanup(func() {
		packageOf = before
	})
}
