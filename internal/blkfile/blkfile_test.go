package blkfile

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func writeRecord(f *os.File, block []byte) error {
	hdr := make([]byte, 8)
	copy(hdr[:4], Magic[:])
	hdr[4] = byte(len(block))
	hdr[5] = byte(len(block) >> 8)
	hdr[6] = byte(len(block) >> 16)
	hdr[7] = byte(len(block) >> 24)
	if _, err := f.Write(hdr); err != nil {
		return err
	}
	_, err := f.Write(block)
	return err
}

func TestReadRecords(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "blk00000.dat")
	f, _ := os.Create(path)
	blocks := [][]byte{make([]byte, 100), make([]byte, 200), make([]byte, 50)}
	for _, b := range blocks {
		writeRecord(f, b)
	}
	f.Close()

	var got []int
	err := ScanAll(dir, func(r Record) error {
		got = append(got, int(r.Size))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0] != 100 || got[1] != 200 || got[2] != 50 {
		t.Fatalf("got %v", got)
	}
}

func TestZeroRunSkipped(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "blk00000.dat")
	f, _ := os.Create(path)
	// Pre-allocated zero region (1 page).
	f.Write(make([]byte, 4096))
	writeRecord(f, make([]byte, 64))
	f.Close()

	count := 0
	err := ScanAll(dir, func(r Record) error {
		count++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expected 1 record after zero run, got %d", count)
	}
}

func TestTrailingPartialTolerated(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "blk00000.dat")
	f, _ := os.Create(path)
	writeRecord(f, make([]byte, 100))
	// Write a header claiming 1000 bytes but only supply 10.
	hdr := make([]byte, 8)
	copy(hdr[:4], Magic[:])
	hdr[4] = 0xe8
	hdr[5] = 0x03
	f.Write(hdr)
	f.Write(make([]byte, 10))
	f.Close()

	count := 0
	err := ScanAll(dir, func(r Record) error {
		count++
		return nil
	})
	if err != nil {
		t.Fatalf("trailing partial should be tolerated, got %v", err)
	}
	if count != 1 {
		t.Fatalf("expected 1 complete record, got %d", count)
	}
}

func TestBadMagicResync(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "blk00000.dat")
	f, _ := os.Create(path)
	// Garbage bytes then a valid record.
	f.Write([]byte{0xde, 0xad, 0xbe, 0xef, 1, 2, 3, 4})
	writeRecord(f, make([]byte, 32))
	f.Close()

	count := 0
	err := ScanAll(dir, func(r Record) error {
		count++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expected resync to find 1 record, got %d", count)
	}
}

func TestListFilesOrder(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"blk00002.dat", "blk00000.dat", "blk00010.dat", "notblk.dat", "blk00001.dat.tmp"} {
		os.WriteFile(filepath.Join(dir, n), []byte{}, 0o644)
	}
	files, err := ListFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	var base []string
	for _, f := range files {
		base = append(base, filepath.Base(f))
	}
	want := []string{"blk00000.dat", "blk00002.dat", "blk00010.dat"}
	if len(base) != len(want) {
		t.Fatalf("files = %v", base)
	}
	for i := range want {
		if base[i] != want[i] {
			t.Fatalf("order mismatch: %v", base)
		}
	}
}

var _ = errors.Is
var _ = io.EOF
