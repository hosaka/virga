package tofu

import (
	"testing"
)

// SetCommand makes path the command that runs as tofu, for the test.
func SetCommand(t *testing.T, path string) {
	t.Helper()

	saved := command
	command = path

	t.Cleanup(func() { command = saved })
}
