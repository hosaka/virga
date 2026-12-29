package seed

import (
	"bytes"
	"errors"
	"io"
	"maps"
	"slices"

	"github.com/kdomanski/iso9660"
)

// Label is the volume label of the image that [Image] writes. IncusOS reads its
// seeds from a device whose volume has this label.
const Label = "SEED_DATA"

// Image writes an ISO 9660 image to w that has files at its root and [Label] as
// its volume label. files has the content of each file by its name, as [Files]
// returns it.
//
// Image builds the image in a temporary directory and removes that directory
// before it returns.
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
