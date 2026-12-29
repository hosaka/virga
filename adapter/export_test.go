package adapter

import (
	"testing"
	"time"
)

// SetTestGrace sets how long interrupted tests may take to end before they are killed, for the rest of the test.
func SetTestGrace(t *testing.T, d time.Duration) {
	before := testGrace
	testGrace = d

	t.Cleanup(func() {
		testGrace = before
	})
}

// IgnoreImages adds the line that ignores install images to dir's .gitignore, as Init does.
func IgnoreImages(dir string) error {
	return ignoreImages(dir)
}
