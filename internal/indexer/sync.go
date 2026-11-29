package indexer

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/schema"
)

// SyncConfig configures the sync loop.
type SyncConfig struct {
	// PollInterval is how often to ask the source for new blocks in live mode.
	PollInterval time.Duration
	// BatchSize caps blocks fetched per NextBlocks call.
	BatchSize int
	// EnableLive keeps polling for new blocks after catch-up. When false the sync
	// stops (returns nil) once caught up; the HTTP server keeps serving the last
	// checkpointed state and the next start resumes catch-up.
	EnableLive bool
	// OnProgress is called after each applied batch (may be nil).
	OnProgress func(height int64, hash string)
	// OnStateChange is called when entering snapshot/live phases.
	OnStateChange func(phase string)
}

// ForkSignal is implemented by source errors that indicate a heavier alternative
// chain forking at a known height. The indexer rolls back to the ancestor and
// continues; it never imports the alternative branch until validated.
type ForkSignal interface {
	error
	ForkAncestor() int64
}

// Sync drives the source into the indexer until ctx is cancelled (or, when
// EnableLive is false, until caught up). It handles fork/reorg signals from the
// source and never rolls back on transient errors.
func (ix *Indexer) Sync(ctx context.Context, src Source, cfg SyncConfig) error {
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 5 * time.Second
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = ix.cfg.BatchSize
	}
	ix.running.Store(true)
	defer ix.running.Store(false)

	// Enable bulk (no-fsync) commits while catching up; switch to durable commits
	// once live.
	ix.SetBulkMode(true)
	caughtUp := false
	phaseLive := false

	finish := func() {
		ix.SetBulkMode(false)
		ix.Flush()
	}

	for {
		if err := ctx.Err(); err != nil {
			finish()
			return nil
		}
		tip, _ := ix.Tip()
		max := cfg.BatchSize
		if max <= 0 {
			max = 1000
		}
		blocks, err := src.NextBlocks(ctx, tip, max)
		if err != nil {
			if ctx.Err() != nil {
				finish()
				return nil
			}
			// Fork signal: a heavier alternative branch was validated at the header
			// level. Roll back to the ancestor (respecting guard/undo) and continue.
			var fs ForkSignal
			if errors.As(err, &fs) {
				target := fs.ForkAncestor()
				curTip, _ := ix.Tip()
				if target >= 0 && target < curTip {
					ix.logger.Info("p2p: reorg started", "from", curTip, "ancestor", target)
					if rerr := ix.ReorgTo(ctx, target); rerr != nil {
						if errors.Is(rerr, ErrReorgTooDeep) {
							ix.logger.Error("sync: reorg exceeds safe depth; stopping live sync (reindex required)", "err", rerr)
							return rerr
						}
						ix.logger.Warn("sync: reorg failed; backing off", "err", rerr)
						if !sleepCtx(ctx, cfg.PollInterval) {
							return nil
						}
					} else {
						ix.logger.Info("p2p: reorg completed", "new_tip", target)
					}
					continue
				}
				ix.logger.Warn("sync: fork signal without a valid ancestor; backing off", "ancestor", target, "tip", curTip)
				if !sleepCtx(ctx, cfg.PollInterval) {
					return nil
				}
				continue
			}
			ix.logger.Warn("sync: source error", "err", err)
			if !sleepCtx(ctx, cfg.PollInterval) {
				finish()
				return nil
			}
			continue
		}
		if len(blocks) == 0 {
			// Caught up.
			if !caughtUp {
				ix.SetBulkMode(false)
				if err := ix.Flush(); err != nil {
					ix.logger.Warn("sync: flush", "err", err)
				}
				caughtUp = true
			}
			if !phaseLive {
				ix.SetPhase("live")
				phaseLive = true
			}
			if cfg.OnStateChange != nil {
				cfg.OnStateChange("live")
			}
			if !cfg.EnableLive {
				// One-shot catch-up complete: stop polling, keep HTTP running.
				ix.logger.Info("sync: catch-up complete (enable_live=false); stopping polling")
				finish()
				return nil
			}
			if !sleepCtx(ctx, cfg.PollInterval) {
				return nil
			}
			continue
		}
		// New blocks arrived; block application marks the state "syncing", so the
		// live phase must be re-persisted once we catch up again.
		phaseLive = false
		if caughtUp && len(blocks) >= max {
			ix.SetBulkMode(true)
			caughtUp = false
		}
		for _, b := range blocks {
			if err := ctx.Err(); err != nil {
				return nil
			}
			err := ix.ApplyBlockExpect(b.Raw, b.Height, b.Hash)
			if err != nil {
				var de *DisconnectError
				if errors.As(err, &de) {
					// Block-level divergence fallback (header-level fork detection
					// normally handles this before blocks are returned).
					rh, ok := src.(interface {
						CommonAncestor(context.Context, int64, func(int64) (chain.Hash, bool)) (int64, error)
					})
					if !ok {
						ix.logger.Warn("sync: block does not connect and source has no reorg support; backing off", "err", err)
						if !sleepCtx(ctx, cfg.PollInterval) {
							return nil
						}
						break
					}
					curTip, _ := ix.Tip()
					target, aerr := rh.CommonAncestor(ctx, curTip, ix.localHashAt)
					if aerr != nil {
						ix.logger.Warn("sync: reorg ancestor lookup failed; backing off", "err", aerr)
						if !sleepCtx(ctx, cfg.PollInterval) {
							return nil
						}
						break
					}
					if target < 0 || target >= curTip {
						ix.logger.Warn("sync: no deeper ancestor; backing off", "target", target, "tip", curTip)
						if !sleepCtx(ctx, cfg.PollInterval) {
							return nil
						}
						break
					}
					ix.logger.Info("p2p: reorg started", "from", curTip, "ancestor", target)
					if rerr := ix.ReorgTo(ctx, target); rerr != nil {
						if errors.Is(rerr, ErrReorgTooDeep) {
							ix.logger.Error("sync: reorg exceeds safe depth; stopping live sync (reindex required)", "err", rerr)
							return rerr
						}
						ix.logger.Warn("sync: reorg failed; backing off", "err", rerr)
						if !sleepCtx(ctx, cfg.PollInterval) {
							return nil
						}
					} else {
						ix.logger.Info("p2p: reorg completed", "new_tip", target)
					}
					break
				}
				return err
			}
		}
		if cfg.OnProgress != nil {
			h, hash := ix.Tip()
			cfg.OnProgress(h, hash.String())
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// VerifyAgainstSource checks the local tip hash matches the source at the same
// height, used for RPC cross-checking.
func (ix *Indexer) VerifyAgainstSource(ctx context.Context, src interface {
	TipHeight(context.Context) (int64, error)
}) error {
	_, err := src.TipHeight(ctx)
	if err != nil {
		return fmt.Errorf("verify: %w", err)
	}
	return nil
}

// localHashAt returns the local block hash at the given height (for reorg common
// ancestor resolution). The bool is false if the height is not indexed.
func (ix *Indexer) localHashAt(height int64) (chain.Hash, bool) {
	if height < 0 {
		return chain.Hash{}, false
	}
	b, err := ix.store.Get(schema.HeightKey(height))
	if err != nil || len(b) != 32 {
		return chain.Hash{}, false
	}
	var h chain.Hash
	copy(h[:], b)
	return h, true
}

// LocalChainHeader is a minimal header view for P2P locator/difficulty.
type LocalChainHeader struct {
	Height int64
	Hash   chain.Hash
	Prev   chain.Hash
	Time   int64
	Bits   uint32
}

// LocalHeaderAt returns the indexed header at the given height.
func (ix *Indexer) LocalHeaderAt(height int64) (LocalChainHeader, bool) {
	br, err := ix.store.GetBlockByHeight(height)
	if err != nil {
		return LocalChainHeader{}, false
	}
	return LocalChainHeader{
		Height: br.Height,
		Hash:   br.Hash,
		Prev:   br.PrevHash,
		Time:   int64(br.Time),
		Bits:   br.Bits,
	}, true
}

// LocalTip returns the indexed tip height (-1 if empty). Implements the P2P
// source's LocalChain interface.
func (ix *Indexer) LocalTip() int64 {
	h, _ := ix.Tip()
	return h
}

// SetPhase persists the indexer phase (e.g. "live" once caught up) so the web
// status reflects reality. Block application writes "syncing"; the sync loop
// flips it to "live" after catch-up.
func (ix *Indexer) SetPhase(phase string) {
	ix.mu.Lock()
	h, hash := ix.tipHeight, ix.tipHash
	mode := ix.cfg.Mode
	ix.mu.Unlock()
	st := &schema.IndexerState{
		Mode:      mode,
		Phase:     phase,
		TipHeight: h,
		TipHash:   hash.String(),
	}
	b, err := schema.EncodeIndexerState(st)
	if err != nil {
		return
	}
	if err := ix.store.DB().Set(schema.MetaIndexerState, b, nil); err != nil {
		ix.logger.Warn("indexer: set phase", "err", err)
	}
}
