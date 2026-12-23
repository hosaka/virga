package tofu

import (
	"testing"
)

// The parts of an apply's step around tofu's init, for a test that runs tofu itself.
var (
	Environment   = environment
	WriteOverride = writeOverride
	CheckBackend  = checkBackend
)

// SetCommand makes path the command that runs as tofu, for the test.
func SetCommand(t *testing.T, path string) {
	t.Helper()

	saved := command
	command = path

	t.Cleanup(func() { command = saved })
}
