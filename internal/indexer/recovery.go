// Package indexer builds and maintains the explorer's searchable index from Yenten
// block data: bootstrap archive (offline), P2P and optional RPC.
package indexer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"sync"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/blkfile"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/consensus"
)

// BlockLoc identifies where a block lives in the blk files.
type BlockLoc struct {
	File   int
	Offset int64
	Size   uint32
}

// HeaderInfo is the minimal header data tracked during chain recovery.
type HeaderInfo struct {
	Hash   chain.Hash
	Prev   chain.Hash
	Bits   uint32
	Time   uint32
	Loc    BlockLoc
	Work   *big.Int // cumulative work up to and including this block
	Height int64    // assigned after chain selection
}

// HashResolver resolves a block-identity hash for an 80-byte header. It allows
// the recovery scan to use Yenten Core's hashes/ cache instead of recomputing
// the expensive Yespower hash for pre-2023 blocks.
type HashResolver interface {
	Lookup(header80 []byte) (chain.Hash, bool, error)
}

// ChainRecovery rebuilds the active chain from blk files by header graph +
// cumulative work, resolving forks by heaviest work (longest valid chain).
type ChainRecovery struct {
	blocksDir string
	logger    *slog.Logger
	resolver  HashResolver

	mu      sync.Mutex
	headers map[chain.Hash]*HeaderInfo
}

// NewChainRecovery creates a recovery helper. resolver may be nil, in which case
// block hashes are computed directly (slow for pre-2023 Yespower blocks).
func NewChainRecovery(blocksDir string, resolver HashResolver, logger *slog.Logger) *ChainRecovery {
	if logger == nil {
		logger = slog.Default()
	}
	return &ChainRecovery{blocksDir: blocksDir, logger: logger, resolver: resolver}
}

// Progress reports scan progress.
type RecoveryProgress func(scanned int64, unique int)

// Scan walks every blk file, parses headers and builds the header graph.
func (cr *ChainRecovery) Scan(ctx context.Context, prog RecoveryProgress) error {
	files, err := blkfile.ListFiles(cr.blocksDir)
	if err != nil {
		return fmt.Errorf("recovery: list blocks: %w", err)
	}
	if len(files) == 0 {
		return fmt.Errorf("recovery: no blk files in %s", cr.blocksDir)
	}
	headers := make(map[chain.Hash]*HeaderInfo, 2_500_000)
	var scanned int64
	for _, path := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		r, err := blkfile.Open(path)
		if err != nil {
			return err
		}
		for {
			rec, err := r.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if errors.Is(err, io.ErrUnexpectedEOF) {
				break
			}
			if err != nil {
				cr.logger.Warn("recovery: read record", "file", path, "err", err)
				break
			}
			hdr := make([]byte, chain.HeaderLen)
			if _, err := r.ReadAt(hdr, rec.Offset); err != nil {
				r.Close()
				return fmt.Errorf("recovery: read header at %s:%d: %w", path, rec.Offset, err)
			}
			// Prefer the cached hash (avoids slow Yespower) when available and
			// consistent; only compute directly on cache miss.
			var hash chain.Hash
			resolved := false
			if cr.resolver != nil {
				if cached, ok, lerr := cr.resolver.Lookup(hdr); lerr == nil && ok {
					hash = cached
					resolved = true
				}
			}
			if !resolved {
				hash, err = chain.BlockHash(hdr)
				if err != nil {
					r.Close()
					return err
				}
			}
			var prev chain.Hash
			copy(prev[:], hdr[4:36])
			bits := readU32LE(hdr[72:])
			tm := readU32LE(hdr[68:])
			headers[hash] = &HeaderInfo{
				Hash: hash,
				Prev: prev,
				Bits: bits,
				Time: tm,
				Loc:  BlockLoc{File: rec.File, Offset: rec.Offset, Size: rec.Size},
			}
			scanned++
			if prog != nil && scanned%50000 == 0 {
				prog(scanned, len(headers))
			}
		}
		r.Close()
	}
	cr.mu.Lock()
	cr.headers = headers
	cr.mu.Unlock()
	if prog != nil {
		prog(scanned, len(headers))
	}
	return nil
}

// Headers returns the scanned header map.
func (cr *ChainRecovery) Headers() map[chain.Hash]*HeaderInfo {
	cr.mu.Lock()
	defer cr.mu.Unlock()
	return cr.headers
}

// ActiveChain selects the active chain (heaviest cumulative work) and returns
// the ordered headers genesis..tip. It computes cumulative work and assigns
// heights. Ties are broken by timestamp then hash for determinism.
func (cr *ChainRecovery) ActiveChain() ([]*HeaderInfo, error) {
	cr.mu.Lock()
	headers := cr.headers
	cr.mu.Unlock()
	if len(headers) == 0 {
		return nil, errors.New("recovery: no headers scanned")
	}

	// Build children index.
	children := make(map[chain.Hash][]chain.Hash, len(headers))
	var roots []chain.Hash
	for h, info := range headers {
		if info.Prev.IsZero() {
			roots = append(roots, h)
			continue
		}
		if _, ok := headers[info.Prev]; ok {
			children[info.Prev] = append(children[info.Prev], h)
		} else {
			// Orphan (parent not in blk files). Treat as a root candidate only
			// if it's genesis; otherwise it cannot be part of a valid chain.
		}
	}
	if len(roots) == 0 {
		return nil, errors.New("recovery: no genesis block found in blk files")
	}
	// Pick the genesis: the root with the lowest height implied (there should be
	// exactly one true genesis; if multiple roots, choose the one whose hash
	// matches the known Yenten genesis if present).
	genesis := roots[0]
	if len(roots) > 1 {
		want := chain.MustHash(GenesisHashMain)
		for _, r := range roots {
			if r == want {
				genesis = r
				break
			}
		}
	}

	// DFS compute cumulative work; track best tip.
	type node struct {
		hash chain.Hash
		work *big.Int
	}
	var bestHash chain.Hash
	var bestWork *big.Int
	bestTime := uint32(0)

	// Iterative DFS to avoid deep recursion (2.3M blocks).
	type frame struct {
		hash  chain.Hash
		child int
	}
	stack := []frame{{hash: genesis}}
	work := map[chain.Hash]*big.Int{genesis: consensus.BlockProof(headers[genesis].Bits)}
	visited := 0
	for len(stack) > 0 {
		top := &stack[len(stack)-1]
		kids := children[top.hash]
		if top.child < len(kids) {
			ch := kids[top.child]
			top.child++
			// Only descend if not visited (avoid cycles).
			if _, ok := work[ch]; ok {
				continue
			}
			w := new(big.Int).Add(work[top.hash], consensus.BlockProof(headers[ch].Bits))
			work[ch] = w
			stack = append(stack, frame{hash: ch})
			visited++
			if visited%1_000_000 == 0 {
				cr.logger.Info("recovery: work traversal", "visited", visited)
			}
		} else {
			// leaf or done: consider as tip candidate
			h := top.hash
			w := work[h]
			if bestWork == nil || w.Cmp(bestWork) > 0 ||
				(w.Cmp(bestWork) == 0 && (headers[h].Time > bestTime ||
					(headers[h].Time == bestTime && bytesGreater(h, bestHash)))) {
				bestWork = w
				bestHash = h
				bestTime = headers[h].Time
			}
			stack = stack[:len(stack)-1]
		}
	}

	// Walk back from best tip to genesis.
	var rev []*HeaderInfo
	cur := bestHash
	seen := make(map[chain.Hash]bool)
	for {
		if seen[cur] {
			return nil, fmt.Errorf("recovery: cycle at %s", cur.String())
		}
		seen[cur] = true
		info := headers[cur]
		rev = append(rev, info)
		if info.Prev.IsZero() {
			break
		}
		next, ok := headers[info.Prev]
		if !ok {
			return nil, fmt.Errorf("recovery: broken chain at %s (missing prev)", cur.String())
		}
		cur = info.Prev
		_ = next
	}
	// Reverse into genesis..tip.
	chainList := make([]*HeaderInfo, len(rev))
	for i := range rev {
		chainList[len(rev)-1-i] = rev[i]
		chainList[len(rev)-1-i].Height = int64(len(rev) - 1 - i)
	}
	return chainList, nil
}

// GenesisHashMain is the Yenten mainnet genesis block hash.
const GenesisHashMain = "00001828d845205a951f9609e011775e035b00c7fb476310261ef30460cdccab"

func bytesGreater(a, b chain.Hash) bool {
	for i := 0; i < 32; i++ {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

func readU32LE(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}

// ReadRawBlock reads full block bytes for a locator from the blk file.
func (cr *ChainRecovery) ReadRawBlock(loc BlockLoc) ([]byte, error) {
	path := fmt.Sprintf("%s/blk%05d.dat", cr.blocksDir, loc.File)
	f, err := openFile(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, loc.Size)
	if _, err := f.ReadAt(buf, loc.Offset); err != nil {
		return nil, err
	}
	return buf, nil
}
