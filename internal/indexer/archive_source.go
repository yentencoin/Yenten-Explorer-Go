package indexer

import (
	"context"
	"fmt"
	"os"
	"sync"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
)

// ArchiveSource replays the pre-recovered active chain from blk files. It is
// used for the offline bootstrap import and as the initial chain provider in p2p
// mode (to load history before live sync takes over).
type ArchiveSource struct {
	chainList []*HeaderInfo // genesis..tip
	blocksDir string
	byHeight  []*HeaderInfo

	mu    sync.Mutex
	files map[int]*os.File
}

// NewArchiveSource creates a source from a recovered active chain.
func NewArchiveSource(blocksDir string, chainList []*HeaderInfo) *ArchiveSource {
	return &ArchiveSource{
		chainList: chainList,
		blocksDir: blocksDir,
		byHeight:  chainList,
		files:     make(map[int]*os.File),
	}
}

// TipHeight returns the recovered tip height.
func (a *ArchiveSource) TipHeight(ctx context.Context) (int64, error) {
	if len(a.chainList) == 0 {
		return -1, nil
	}
	return a.chainList[len(a.chainList)-1].Height, nil
}

// NextBlocks returns blocks with height in (from, from+max].
func (a *ArchiveSource) NextBlocks(ctx context.Context, from int64, max int) ([]BlockData, error) {
	start := from + 1
	if start < 0 {
		start = 0
	}
	if start >= int64(len(a.byHeight)) {
		return nil, nil
	}
	end := start + int64(max)
	if end > int64(len(a.byHeight)) {
		end = int64(len(a.byHeight))
	}
	out := make([]BlockData, 0, end-start)
	for h := start; h < end; h++ {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		info := a.byHeight[h]
		raw, err := a.readBlock(info.Loc)
		if err != nil {
			return out, fmt.Errorf("archive: read block %d: %w", h, err)
		}
		out = append(out, BlockData{Height: h, Raw: raw, Hash: info.Hash})
	}
	return out, nil
}

func (a *ArchiveSource) readBlock(loc BlockLoc) ([]byte, error) {
	a.mu.Lock()
	f, ok := a.files[loc.File]
	if !ok {
		var err error
		f, err = os.Open(fmt.Sprintf("%s/blk%05d.dat", a.blocksDir, loc.File))
		if err != nil {
			a.mu.Unlock()
			return nil, err
		}
		a.files[loc.File] = f
	}
	a.mu.Unlock()
	buf := make([]byte, loc.Size)
	if _, err := f.ReadAt(buf, loc.Offset); err != nil {
		return nil, err
	}
	return buf, nil
}

// Close closes any open blk files.
func (a *ArchiveSource) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, f := range a.files {
		f.Close()
	}
	a.files = make(map[int]*os.File)
	return nil
}

// Header returns the header info at a height in the source chain.
func (a *ArchiveSource) Header(height int64) *HeaderInfo {
	if height < 0 || height >= int64(len(a.byHeight)) {
		return nil
	}
	return a.byHeight[height]
}

// HashAt returns the block hash at a height.
func (a *ArchiveSource) HashAt(height int64) (chain.Hash, bool) {
	if height < 0 || height >= int64(len(a.byHeight)) {
		return chain.Hash{}, false
	}
	return a.byHeight[height].Hash, true
}

// Len returns the chain length.
func (a *ArchiveSource) Len() int { return len(a.byHeight) }
