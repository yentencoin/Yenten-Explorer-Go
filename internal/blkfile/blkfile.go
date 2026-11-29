// Package blkfile reads Yenten/Qtum-style blk*.dat block files.
//
// Each blk?????.dat file is a sequence of records:
//
//	[4-byte network magic][4-byte little-endian size][size bytes of block]
//
// Yenten inherits this format from Bitcoin Core 0.17 (blocks/blkNNNNN.dat).
// Files may contain pre-allocated zero regions and a partially-written trailing
// record; both are handled by the reader. See docs/CHAIN_FORMAT.md.
package blkfile

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
)

// Magic is the Yenten mainnet network message start (chainparams.cpp).
var Magic = [4]byte{0xad, 0x5a, 0xeb, 0x9f}

// MaxRecordSize bounds a single record; Yenten blocks are far below this.
const MaxRecordSize = 8_000_000

// ErrZeroRun indicates a run of zero bytes (pre-allocation) rather than a valid
// record. The reader skips to the next occurrence of the magic.
var ErrZeroRun = errors.New("blkfile: zero run (pre-allocated space)")

// Record locates one block record inside a blk file.
type Record struct {
	File   int    // blk file number
	Offset int64  // offset of the block data (after magic+size)
	Size   uint32 // block size in bytes
}

// DataOffset returns the file offset of the record's block header.
func (r Record) DataOffset() int64 { return r.Offset }

var blkName = regexp.MustCompile(`^blk(\d{5})\.dat$`)

// ListFiles returns the sorted list of blk*.dat file paths in dir.
func ListFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if blkName.MatchString(e.Name()) {
			files = append(files, filepath.Join(dir, e.Name()))
		}
	}
	sort.Slice(files, func(i, j int) bool {
		return fileNum(files[i]) < fileNum(files[j])
	})
	return files, nil
}

func fileNum(path string) int {
	m := blkName.FindStringSubmatch(filepath.Base(path))
	if m == nil {
		return -1
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// Reader iterates records in a single blk file.
type Reader struct {
	f      *os.File
	path   string
	fileNo int
	offset int64
	size   int64
}

// Open opens a blk file for reading. The file is never modified.
func Open(path string) (*Reader, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	return &Reader{f: f, path: path, fileNo: fileNum(path), offset: 0, size: info.Size()}, nil
}

// Close closes the underlying file.
func (r *Reader) Close() error { return r.f.Close() }

// Next returns the next record. It returns io.EOF when the file is exhausted.
// Malformed or partially-written trailing records return io.ErrUnexpectedEOF.
// Zero runs (pre-allocated space) are skipped automatically.
func (r *Reader) Next() (Record, error) {
	var hdr [8]byte
	for {
		if r.offset+8 > r.size {
			return Record{}, io.EOF
		}
		if _, err := r.f.ReadAt(hdr[:], r.offset); err != nil {
			if errors.Is(err, io.EOF) {
				return Record{}, io.EOF
			}
			return Record{}, err
		}
		var magic [4]byte
		copy(magic[:], hdr[:4])
		size := binary.LittleEndian.Uint32(hdr[4:8])

		if magic != Magic {
			// Pre-allocated zero region or corruption. Skip forward one byte to
			// resynchronise on the next magic. Zero runs are expected; other
			// mismatches surface as skipped bytes, which the indexer reports.
			if r.offset%4096 == 0 && isZero(hdr[:]) {
				// Skip a whole page of zeros quickly.
				r.offset += 4096
				continue
			}
			r.offset++
			continue
		}
		if size == 0 || size > MaxRecordSize {
			return Record{}, fmt.Errorf("blkfile: %s: invalid record size %d at offset %d", r.path, size, r.offset)
		}
		if r.offset+8+int64(size) > r.size {
			return Record{}, io.ErrUnexpectedEOF
		}
		rec := Record{File: r.fileNo, Offset: r.offset + 8, Size: size}
		r.offset += 8 + int64(size)
		return rec, nil
	}
}

// ReadBlock reads the full block data for a record.
func (r *Reader) ReadBlock(rec Record) ([]byte, error) {
	buf := make([]byte, rec.Size)
	if _, err := r.f.ReadAt(buf, rec.Offset); err != nil {
		return nil, err
	}
	return buf, nil
}

func isZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

// ScanAll opens every blk file in dir and invokes fn for each record in file
// order. It stops on the first error from fn or a fatal read error. Trailing
// partial records (UnexpectedEOF) are tolerated and reported via a successful
// return.
func ScanAll(dir string, fn func(Record) error) error {
	files, err := ListFiles(dir)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("blkfile: no blk*.dat files found in %s", dir)
	}
	for _, path := range files {
		if err := scanFile(path, fn); err != nil {
			if errors.Is(err, io.ErrUnexpectedEOF) {
				// Partial trailing record: stop, the rest is not yet written.
				return nil
			}
			return err
		}
	}
	return nil
}

func scanFile(path string, fn func(Record) error) error {
	r, err := Open(path)
	if err != nil {
		return err
	}
	defer r.Close()
	for {
		rec, err := r.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := fn(rec); err != nil {
			return err
		}
	}
}

// ReadAt reads len(p) bytes starting at off within the file.
func (r *Reader) ReadAt(p []byte, off int64) (int, error) { return r.f.ReadAt(p, off) }
