package seed

import (
	"bytes"
	"errors"
	"io"
	"maps"
	"slices"

	"github.com/kdomanski/iso9660"
)

// Label is the volume label IncusOS looks for on a seed device.
const Label = "SEED_DATA"

// Image writes an ISO 9660 image labelled SEED_DATA with the files at its root.
func Image(w io.Writer, files map[string][]byte) (err error) {
	iw, err := iso9660.NewWriter()
	if err != nil {
		return err
	}

	defer func() { err = errors.Join(err, iw.Cleanup()) }()

	for _, name := range slices.Sorted(maps.Keys(files)) {
		err := iw.AddFile(bytes.NewReader(files[name]), name)
		if err != nil {
			return err
		}
	}

	return iw.WriteTo(w, Label)
}
