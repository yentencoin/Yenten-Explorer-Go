// Command explorer runs the Yenten block explorer: a single Go process that
// indexes the Yenten blockchain into Pebble and serves the web site and JSON API
// over HTTPS.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/bootstrap"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/config"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/coreindex"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/httpapi"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/indexer"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/metrics"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/p2p"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/query"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/rpc"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/store"
	appver "github.com/yentencoin/Yenten-Explorer-Go/internal/version"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "fatal: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		cfgPath       = flag.String("config", "", "path to JSON config file")
		bootstrapCmd  = flag.String("bootstrap", "", "extract the official .7z block-data archive from this path and exit")
		blocksDir     = flag.String("blocks-dir", "", "blocks directory (overrides config) for bootstrap extraction")
		showVersion   = flag.Bool("version", false, "print version and exit")
		download      = flag.Bool("download-bootstrap", false, "download the official bootstrap archive to data_dir and exit")
		resetIndex    = flag.Bool("reset-index", false, "delete the Pebble index directory and exit (forces full re-index)")
		pruneUndoFlag = flag.Bool("prune-undo", false, "delete undo records older than indexer.undo_window and exit")
		pruneDryRun   = flag.Bool("dry-run", false, "with -prune-undo: report what would be deleted without deleting")
	)
	flag.Parse()

	if *showVersion {
		fmt.Println("yenten-explorer", appver.Version)
		return nil
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	if *download {
		return downloadBootstrap(logger)
	}

	if *bootstrapCmd != "" {
		return runBootstrap(*bootstrapCmd, *blocksDir, logger)
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	setLogLevel(logger, cfg.LogLevel)
	logger.Info("yenten-explorer starting", "version", appver.Version, "mode", cfg.SourceMode, "data_dir", cfg.DataDir)

	if *resetIndex {
		dir := cfg.PebblePath()
		logger.Warn("reset-index: deleting Pebble directory", "dir", dir)
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("reset-index: %w", err)
		}
		logger.Info("reset-index: done; next start will re-index from scratch")
		return nil
	}

	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}

	if *pruneUndoFlag {
		st, err := store.Open(store.Options{
			Dir:          cfg.PebblePath(),
			CacheSize:    cfg.Pebble.CacheBytes,
			MemTableSize: cfg.Pebble.MemTableBytes,
			MaxOpenFiles: cfg.Pebble.MaxOpenFiles,
		})
		if err != nil {
			return err
		}
		defer st.Close()
		return pruneUndo(st, cfg.Indexer.UndoWindow, *pruneDryRun, logger)
	}

	// Open the store (single process owns Pebble).
	st, err := store.Open(store.Options{
		Dir:          cfg.PebblePath(),
		CacheSize:    cfg.Pebble.CacheBytes,
		MemTableSize: cfg.Pebble.MemTableBytes,
		MaxOpenFiles: cfg.Pebble.MaxOpenFiles,
	})
	if err != nil {
		return err
	}
	defer st.Close()

	ix, err := indexer.New(st, indexer.Config{
		BatchSize:       cfg.Indexer.BatchSize,
		Workers:         cfg.Indexer.Workers,
		ReorgDepthGuard: cfg.Indexer.ReorgDepthGuard,
		UndoWindow:      cfg.Indexer.UndoWindow,
		VerifyPoW:       cfg.Indexer.VerifyPoW,
		Mode:            cfg.SourceMode,
	}, logger)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Build the block source based on mode.
	src, snapshot, err := buildSource(ctx, cfg, ix, logger)
	if err != nil {
		return fmt.Errorf("source: %w", err)
	}
	if src != nil {
		defer src.Close()
	}

	// Background aggregates (rich list etc).
	q := query.New(st, ix, cfg.HTTP.MaxPageSize)
	bg := query.NewBackground(st, 1000, logger)
	go bg.Run(ctx, 5*time.Minute)

	met := metrics.New()
	srv, err := httpapi.New(httpapi.Options{
		Config:         &cfg.HTTP,
		BaseURL:        baseURL(cfg),
		Query:          q,
		Store:          st,
		Logger:         logger,
		Metrics:        met,
		Snapshot:       snapshot,
		TrustedProxies: cfg.TrustedProxies,
	})
	if err != nil {
		return err
	}

	// Start the indexer sync loop in the background. Each applied batch
	// invalidates the response cache so dynamic pages reflect the new tip.
	if src != nil {
		go func() {
			logger.Info("indexer: starting sync", "mode", cfg.SourceMode)
			if err := ix.Sync(ctx, src, indexer.SyncConfig{
				BatchSize:    cfg.Indexer.BatchSize,
				PollInterval: 5 * time.Second,
				EnableLive:   cfg.P2P.EnableLive,
				OnProgress: func(height int64, hash string) {
					srv.InvalidateCache()
				},
				OnStateChange: func(phase string) {
					srv.InvalidateCache()
					logger.Info("indexer: state", "phase", phase)
				},
			}); err != nil && ctx.Err() == nil {
				logger.Error("indexer: sync stopped", "err", err)
			}
		}()
	}

	httpSrv := &http.Server{
		Addr:              cfg.HTTP.BindAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: cfg.HTTP.HeaderTimeout.Std(),
		ReadTimeout:       cfg.HTTP.ReadTimeout.Std(),
		WriteTimeout:      cfg.HTTP.WriteTimeout.Std(),
		IdleTimeout:       cfg.HTTP.IdleTimeout.Std(),
		MaxHeaderBytes:    cfg.HTTP.MaxHeaderBytes,
	}

	errCh := make(chan error, 1)
	go func() {
		// Create the listener ourselves so we can enforce MaxConns at the TCP
		// layer (in addition to the per-request in-flight cap).
		ln, lerr := net.Listen("tcp", cfg.HTTP.BindAddr)
		if lerr != nil {
			errCh <- lerr
			return
		}
		ln = srv.WrapListener(ln)
		if cfg.HTTP.TLSCertFile != "" && cfg.HTTP.TLSKeyFile != "" {
			logger.Info("http: listening (TLS)", "addr", cfg.HTTP.BindAddr, "max_conns", cfg.HTTP.MaxConns)
			errCh <- httpSrv.ServeTLS(ln, cfg.HTTP.TLSCertFile, cfg.HTTP.TLSKeyFile)
		} else {
			logger.Info("http: listening", "addr", cfg.HTTP.BindAddr, "max_conns", cfg.HTTP.MaxConns)
			errCh <- httpSrv.Serve(ln)
		}
	}()

	// Graceful shutdown.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	select {
	case err := <-errCh:
		if err != nil && err != http.ErrServerClosed {
			return err
		}
	case sig := <-sigCh:
		logger.Info("shutdown: signal", "signal", sig.String())
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer shutdownCancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		logger.Warn("shutdown: http", "err", err)
	}
	// Stop indexer and flush to checkpoint.
	cancel()
	ix.SetBulkMode(false)
	if err := ix.Flush(); err != nil {
		logger.Warn("shutdown: flush", "err", err)
	}
	logger.Info("shutdown: complete")
	return nil
}

func buildSource(ctx context.Context, cfg *config.Config, ix *indexer.Indexer, logger *slog.Logger) (indexer.Source, bool, error) {
	switch cfg.SourceMode {
	case "archive":
		ch, err := recoverArchive(ctx, cfg, logger)
		if err != nil {
			return nil, false, err
		}
		logger.Info("archive: recovered active chain", "height", ch[len(ch)-1].Height)
		return indexer.NewArchiveSource(cfg.BlocksDir, ch), true, nil
	case "p2p":
		// Recover archive history first (if present), then live via P2P.
		client := p2p.NewClient(p2p.Config{
			Peers:          cfg.P2P.Peers,
			ConnectTimeout: cfg.P2P.ConnectTimeout.Std(),
			ReadTimeout:    cfg.P2P.ReadTimeout.Std(),
			UserAgent:      cfg.P2P.UserAgent,
			MaxPeers:       cfg.P2P.MaxPeers,
			DialRetries:    cfg.P2P.DialRetries,
		}, logger)
		src := p2p.NewSource(client, ix, logger)
		src.SetMaxReorgDepth(int64(cfg.Indexer.ReorgDepthGuard))
		return src, false, nil
	case "rpc":
		client, err := rpc.New(rpc.Config{
			URL: cfg.RPC.URL, User: cfg.RPC.User, Password: cfg.RPC.Password,
			CookieFile: cfg.RPC.CookieFile, Timeout: cfg.RPC.Timeout.Std(),
		})
		if err != nil {
			return nil, false, err
		}
		return rpc.NewSource(client), false, nil
	}
	return nil, false, fmt.Errorf("unknown source mode %q", cfg.SourceMode)
}

// recoverArchive performs offline active-chain recovery from blk files.
func recoverArchive(ctx context.Context, cfg *config.Config, logger *slog.Logger) ([]*indexer.HeaderInfo, error) {
	var resolver indexer.HashResolver
	hashDir := cfg.BlocksDir + "/../hashes"
	if hdb, err := coreindex.OpenHashDB(hashDir); err == nil {
		logger.Info("archive: using hashes/ cache for fast recovery")
		defer hdb.Close()
		resolver = hdb
	} else {
		logger.Warn("archive: hashes/ cache unavailable; recovery will recompute Yespower (slow)", "err", err)
	}
	cr := indexer.NewChainRecovery(cfg.BlocksDir, resolver, logger)
	logger.Info("archive: scanning blk files", "dir", cfg.BlocksDir)
	if err := cr.Scan(ctx, func(n int64, u int) {
		if n%250000 == 0 {
			logger.Info("archive: scanned", "records", n, "unique", u)
		}
	}); err != nil {
		return nil, err
	}
	return cr.ActiveChain()
}

func runBootstrap(archivePath, blocksDir string, logger *slog.Logger) error {
	if blocksDir == "" {
		blocksDir = "./data/blocks"
	}
	logger.Info("bootstrap: extracting", "archive", archivePath, "dest", blocksDir)
	start := time.Now()
	err := bootstrap.ExtractArchive(archivePath, blocksDir, true, false, func(ev bootstrap.Event) {
		if ev.Stage == "extract" && ev.TotalBytes > 0 {
			pct := float64(ev.DoneBytes) / float64(ev.TotalBytes) * 100
			logger.Info("bootstrap: progress", "file", ev.File, "pct", fmt.Sprintf("%.1f%%", pct), "bytes", ev.DoneBytes, "of", ev.TotalBytes)
		}
	})
	if err != nil {
		return err
	}
	logger.Info("bootstrap: complete", "elapsed", time.Since(start))
	return nil
}

func downloadBootstrap(logger *slog.Logger) error {
	const url = "https://github.com/yentencoin/yenten/releases/download/6.0.4/yenten_block_data_standard.7z"
	return fmt.Errorf("download not implemented via this flag; use: curl -L -o yenten_block_data_standard.7z %s", url)
}

func baseURL(cfg *config.Config) string {
	scheme := "http"
	if cfg.HTTP.TLSCertFile != "" {
		scheme = "https"
	}
	host := cfg.HTTP.BindAddr
	if host == "127.0.0.1:8080" || host == "" {
		return ""
	}
	return scheme + "://" + host
}

func setLogLevel(logger *slog.Logger, level string) {
	var l slog.Level
	switch level {
	case "debug":
		l = slog.LevelDebug
	case "warn":
		l = slog.LevelWarn
	case "error":
		l = slog.LevelError
	default:
		l = slog.LevelInfo
	}
	*logger = *slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: l}))
}
