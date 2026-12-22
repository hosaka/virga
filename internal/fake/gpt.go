package fake

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf16"
)

const (
	gptSector     = 512
	gptEntrySize  = 128
	gptEntryCount = 128

	// gptPartition is the size of each partition in sectors, 1 MiB, and where the first one starts.
	gptPartition = 2048
)

// GPTImage writes a sparse disk image with a GPT, a 1 MiB partition per label in order, the first at sector 2048.
func GPTImage(t testing.TB, labels ...string) *os.File {
	t.Helper()

	header := make([]byte, gptSector)
	copy(header, "EFI PART")
	binary.LittleEndian.PutUint64(header[72:], 2)
	binary.LittleEndian.PutUint32(header[80:], gptEntryCount)
	binary.LittleEndian.PutUint32(header[84:], gptEntrySize)

	entries := make([]byte, gptEntryCount*gptEntrySize)

	for i, label := range labels {
		entry := entries[i*gptEntrySize:]
		first := uint64(gptPartition * (i + 1))

		entry[0] = 1 // any type but zero, which marks an entry unused
		binary.LittleEndian.PutUint64(entry[32:], first)
		binary.LittleEndian.PutUint64(entry[40:], first+gptPartition-1)

		for j, unit := range utf16.Encode([]rune(label)) {
			binary.LittleEndian.PutUint16(entry[56+2*j:], unit)
		}
	}

	f, err := os.Create(filepath.Join(t.TempDir(), "disk.img"))
	if err != nil {
		t.Fatalf("create the image: %v", err)
	}

	t.Cleanup(func() { f.Close() })

	err = f.Truncate(int64(gptPartition*(len(labels)+2)) * gptSector)
	if err != nil {
		t.Fatalf("size the image: %v", err)
	}

	for offset, data := range map[int64][]byte{gptSector: header, 2 * gptSector: entries} {
		_, err = f.WriteAt(data, offset)
		if err != nil {
			t.Fatalf("write the image: %v", err)
		}
	}

	return f
}
