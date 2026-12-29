package stagedcopy_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io/fs"
	"path/filepath"
	"syscall"
	"testing"
)

// opened watches paths and gives those opened since, a file in a watched directory included.
func opened(t *testing.T, paths ...string) func() []string {
	t.Helper()

	queue, err := syscall.InotifyInit1(syscall.IN_NONBLOCK | syscall.IN_CLOEXEC)
	must(t, err)
	t.Cleanup(func() { must(t, syscall.Close(queue)) })

	watched := map[uint32]string{}

	for _, p := range paths {
		watch, err := syscall.InotifyAddWatch(queue, p, syscall.IN_OPEN)
		must(t, err)

		watched[uint32(watch)] = p //nolint:gosec // a watch is a small positive number
	}

	var found []string

	return func() []string {
		t.Helper()

		events := make([]byte, 4096)

		for {
			n, err := syscall.Read(queue, events)
			if errors.Is(err, syscall.EAGAIN) {
				return found
			}

			must(t, err)

			// Each event is its watch, mask, cookie and name's length, then the name padded with zeros.
			for at := 0; at < n; {
				watch := binary.NativeEndian.Uint32(events[at:])
				end := at + syscall.SizeofInotifyEvent + int(binary.NativeEndian.Uint32(events[at+12:]))
				name := bytes.TrimRight(events[at+syscall.SizeofInotifyEvent:end], "\x00")
				found = append(found, filepath.Join(watched[watch], string(name)))
				at = end
			}
		}
	}
}

// unopened forbids by watching, which holds as root too.
func unopened(t *testing.T, path string) {
	t.Helper()

	var paths []string

	must(t, filepath.WalkDir(path, func(p string, _ fs.DirEntry, err error) error {
		paths = append(paths, p)

		return err
	}))

	since := opened(t, paths...)

	t.Cleanup(func() {
		got := since()
		if len(got) > 0 {
			t.Errorf("opened %q", got)
		}
	})
}

func TestNoIgnoredOrEnvironmentFileIsOpened(t *testing.T) {
	tests := map[string]func(*testing.T, forbidding){
		"listing behind a link":           listSkipsFilesBehindALink,
		"listing an ignored file":         listNeverOpensAnIgnoredFile,
		"listing an ignored directory":    listTakesAnIgnoredDirectory,
		"staging":                         stageCopies,
		"staging an ignored secrets file": stageWritesASecretsFile,
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) { test(t, unopened) })
	}
}
