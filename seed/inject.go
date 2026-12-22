package seed

import (
	"archive/tar"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"unicode/utf16"
)

// Partition is the label of the raw image's partition that IncusOS reads its seeds from.
const Partition = "seed-data"

// sector is the size of a sector of IncusOS's raw image.
const sector = 512

// Tar is a ustar archive of the files, sorted by name, each with mode 0600.
func Tar(files map[string][]byte) ([]byte, error) {
	var b bytes.Buffer

	w := tar.NewWriter(&b)

	for _, name := range slices.Sorted(maps.Keys(files)) {
		err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(files[name])), Format: tar.FormatUSTAR})
		if err != nil {
			return nil, err
		}

		_, err = w.Write(files[name])
		if err != nil {
			return nil, err
		}
	}

	err := w.Close()
	if err != nil {
		return nil, err
	}

	return b.Bytes(), nil
}

// Inject writes seeds, a tar, at the start of the seed partition, the second one in the image's GPT. It writes nothing when that partition isn't labelled seed-data or the tar is larger than it.
func Inject(image io.ReaderAt, w io.WriterAt, seeds []byte) error {
	first, size, err := seedPartition(image)
	if err != nil {
		return err
	}

	if uint64(len(seeds)) > size {
		return fmt.Errorf("the seeds take %d bytes, larger than the %s partition of %d", len(seeds), Partition, size)
	}

	_, err = w.WriteAt(seeds, first)

	return err
}

// seedPartition is where the image's seed partition starts and its size, both in bytes.
func seedPartition(image io.ReaderAt) (first int64, size uint64, err error) {
	header := make([]byte, sector)

	_, err = image.ReadAt(header, sector)
	if err != nil && !errors.Is(err, io.EOF) {
		return 0, 0, err
	}

	if !bytes.HasPrefix(header, []byte("EFI PART")) {
		return 0, 0, errors.New("the image has no GPT")
	}

	entries := binary.LittleEndian.Uint64(header[72:])
	count := binary.LittleEndian.Uint32(header[80:])
	entrySize := binary.LittleEndian.Uint32(header[84:])

	if count < 2 {
		return 0, 0, fmt.Errorf("the image has no second partition, which has to be %s", Partition)
	}

	entry := make([]byte, 128)

	_, err = image.ReadAt(entry, int64(entries*sector)+int64(entrySize))
	if err != nil {
		return 0, 0, fmt.Errorf("the image's second partition entry: %w", err)
	}

	label := partitionLabel(entry[56:128])
	if label != Partition {
		return 0, 0, fmt.Errorf("the image's second partition is labelled %q, not %s", label, Partition)
	}

	start := binary.LittleEndian.Uint64(entry[32:])
	last := binary.LittleEndian.Uint64(entry[40:])

	if last < start {
		return 0, 0, fmt.Errorf("the image's %s partition ends at sector %d, before it starts at %d", Partition, last, start)
	}

	return int64(start * sector), (last - start + 1) * sector, nil
}

// partitionLabel is a partition entry's name, UTF-16LE padded with zeros.
func partitionLabel(name []byte) string {
	units := make([]uint16, len(name)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(name[2*i:])
	}

	return strings.TrimRight(string(utf16.Decode(units)), "\x00")
}
