// Package bootstrap manages the official Yenten block-data .7z archive:
// verification, extraction and structural discovery. It never modifies Yenten
// Core files that already exist and only extracts the blocks/ subtree needed for
// offline import (blocks/blk*.dat and blocks/index LevelDB). chainstate/ is not
// extracted because the explorer builds its own UTXO set.
package bootstrap

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bodgit/sevenzip"
)

// Progress reports extraction progress.
type Progress func(ev Event)

// Event describes a progress update.
type Event struct {
	Stage      string // "verify","open","extract","done"
	File       string
	DoneBytes  int64
	TotalBytes int64
	Entries    int
	Total      int
	Err        error
}

// Archive describes the discovered structure of a Yenten block-data archive.
type Archive struct {
	Path             string
	Size             int64
	BlkFiles         []string // entry names blocks/blk*.dat
	IndexFiles       []string // entry names blocks/index/*
	HasChainstate    bool
	HasHashes        bool
	TotalBlocksBytes int64
}

// Inspect opens the archive and reports its structure without extracting.
func Inspect(path string, prog Progress) (*Archive, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	r, err := sevenzip.OpenReader(path)
	if err != nil {
		return nil, fmt.Errorf("bootstrap: open archive: %w", err)
	}
	defer r.Close()
	a := &Archive{Path: path, Size: info.Size()}
	for _, f := range r.File {
		name := f.Name
		switch {
		case strings.HasPrefix(name, "blocks/") && strings.HasSuffix(name, ".dat") && isBlk(name):
			a.BlkFiles = append(a.BlkFiles, name)
			a.TotalBlocksBytes += int64(f.UncompressedSize)
		case strings.HasPrefix(name, "blocks/index/"):
			a.IndexFiles = append(a.IndexFiles, name)
		case strings.HasPrefix(name, "chainstate/"):
			a.HasChainstate = true
		case strings.HasPrefix(name, "hashes/"):
			a.HasHashes = true
		}
	}
	sort.Strings(a.BlkFiles)
	if prog != nil {
		prog(Event{Stage: "verify", File: path, Total: len(a.BlkFiles), Entries: len(r.File)})
	}
	if len(a.BlkFiles) == 0 {
		return nil, errors.New("bootstrap: archive contains no blocks/blk*.dat files")
	}
	return a, nil
}

func isBlk(name string) bool {
	base := filepath.Base(name)
	if len(base) != len("blk00000.dat") {
		return false
	}
	return strings.HasPrefix(base, "blk") && strings.HasSuffix(base, ".dat")
}

// ExtractOptions controls extraction.
type ExtractOptions struct {
	// DestDir receives the extracted blocks/ subtree.
	DestDir string
	// ExpectSHA256, if non-empty, is verified against the archive file.
	ExpectSHA256 string
	// IncludeIndex extracts blocks/index (required for offline chain recovery).
	IncludeIndex bool
	// Overwrite re-extracts existing files.
	Overwrite bool
}

// VerifySHA256 checks the archive file SHA-256 against want.
func VerifySHA256(path, want string) error {
	if want == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, want) {
		return fmt.Errorf("bootstrap: checksum mismatch: got %s want %s", got, want)
	}
	return nil
}

// FileSHA256 returns the SHA-256 of the archive.
func FileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ExtractArchive extracts the blocks subtree from path into destDir/blocks.
func ExtractArchive(path, destDir string, includeIndex, overwrite bool, prog Progress) error {
	r, err := sevenzip.OpenReader(path)
	if err != nil {
		return fmt.Errorf("bootstrap: open archive: %w", err)
	}
	defer r.Close()

	// Gather selected entries and total uncompressed size.
	var selected []*sevenzip.File
	var totalBytes int64
	for _, f := range r.File {
		name := f.Name
		if strings.HasSuffix(name, "/") || name == "" {
			continue
		}
		if strings.HasPrefix(name, "blocks/") && strings.HasSuffix(name, ".dat") && isBlk(name) {
			selected = append(selected, f)
			totalBytes += int64(f.UncompressedSize)
		} else if includeIndex && strings.HasPrefix(name, "blocks/index/") && !strings.HasSuffix(name, "LOCK") {
			selected = append(selected, f)
			totalBytes += int64(f.UncompressedSize)
		}
	}
	if len(selected) == 0 {
		return errors.New("bootstrap: no extractable entries found")
	}

	if prog != nil {
		prog(Event{Stage: "extract", Total: len(selected), TotalBytes: totalBytes})
	}

	var done int64
	for i, f := range selected {
		rel := filepath.FromSlash(f.Name)
		out := filepath.Join(destDir, rel)
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		if !overwrite {
			if fi, err := os.Stat(out); err == nil && fi.Size() == int64(f.UncompressedSize) {
				done += int64(f.UncompressedSize)
				if prog != nil {
					prog(Event{Stage: "extract", File: f.Name, DoneBytes: done, TotalBytes: totalBytes, Entries: i + 1, Total: len(selected)})
				}
				continue
			}
		}
		rc, err := f.Open()
		if err != nil {
			return fmt.Errorf("bootstrap: open %s: %w", f.Name, err)
		}
		tmp := out + ".tmp"
		w, err := os.Create(tmp)
		if err != nil {
			rc.Close()
			return err
		}
		n, cerr := io.Copy(w, rc)
		rc.Close()
		if cerr != nil {
			w.Close()
			os.Remove(tmp)
			return fmt.Errorf("bootstrap: extract %s: %w", f.Name, cerr)
		}
		if err := w.Close(); err != nil {
			os.Remove(tmp)
			return err
		}
		if n != int64(f.UncompressedSize) {
			os.Remove(tmp)
			return fmt.Errorf("bootstrap: %s size mismatch: got %d want %d", f.Name, n, f.UncompressedSize)
		}
		if err := os.Rename(tmp, out); err != nil {
			os.Remove(tmp)
			return err
		}
		done += n
		if prog != nil {
			prog(Event{Stage: "extract", File: f.Name, DoneBytes: done, TotalBytes: totalBytes, Entries: i + 1, Total: len(selected)})
		}
	}
	if prog != nil {
		prog(Event{Stage: "done", DoneBytes: done, TotalBytes: totalBytes, Total: len(selected)})
	}
	return nil
}
