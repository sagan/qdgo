package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/sagan/qdgo/frontend"
	"github.com/sagan/qdgo/internal/api"
	"github.com/sagan/qdgo/internal/auth"
	"github.com/sagan/qdgo/internal/lock"
	"github.com/sagan/qdgo/internal/notify"
	"github.com/sagan/qdgo/internal/runner"
	"github.com/sagan/qdgo/internal/scheduler"
	"github.com/sagan/qdgo/internal/store"
)

const (
	version        = "0.1.0"
	defaultDataDir = "/var/lib/qdgo"
)

func main() {
	var (
		listenAddr      = flag.String("listen", envOrDefault("QDGO_LISTEN", "127.0.0.1:8171"), "HTTP listen address")
		dataDir         = flag.String("data-dir", envOrDefault("QDGO_DATA_DIR", defaultDataDir), "Data directory for SQLite DB and lock file")
		showVer         = flag.Bool("version", false, "Print version and exit")
		resetAdminToken = flag.Bool("reset-admin-token", false, "Reset admin token to a new random value and exit")
	)
	flag.Parse()

	if *showVer {
		fmt.Printf("qdgo %s\n", version)
		return
	}

	logger := log.New(os.Stdout, "[qdgo] ", log.LstdFlags)

	resolvedDir := *dataDir
	resolvedDB := filepath.Join(resolvedDir, "data.db")

	fileLock, err := lock.Acquire(resolvedDir)
	if err != nil {
		logger.Fatalf("acquire instance lock: %v", err)
	}
	defer func() { _ = fileLock.Release() }()

	st := mustOpenStore(resolvedDB, logger)
	defer st.Close()

	authMgr, initAuth, err := auth.NewManager(st)
	if err != nil {
		logger.Fatalf("init auth manager: %v", err)
	}
	if *resetAdminToken {
		tok, err := auth.GenerateRandomToken(24)
		if err != nil {
			logger.Fatalf("generate admin token: %v", err)
		}
		if err := authMgr.SetAdminToken(tok); err != nil {
			logger.Fatalf("save admin token: %v", err)
		}
		fmt.Printf("Admin token reset successfully. New admin token: %s\n", tok)
		return
	}
	if initAuth.EphemeralAdminToken != "" {
		fmt.Fprintf(os.Stderr, "[qdgo] WARNING: No admin token configured in SQLite. Ephemeral admin token for this run: %s\n", initAuth.EphemeralAdminToken)
	}

	notifier := notify.NewTelegramNotifier()
	taskRunner := runner.NewRunner(st, notifier)
	taskRunner.SetDataDir(resolvedDir)

	if cfg, err := st.GetSettings(); err == nil && strings.TrimSpace(cfg.BunPath) == "" {
		if detected := runner.DetectBunRuntimes(resolvedDir); len(detected) > 0 {
			cfg.BunPath = detected[0].Path
			if err := st.SaveSettings(cfg); err != nil {
				logger.Printf("warning: failed to persist detected bun_path %s: %v", detected[0].Path, err)
			} else {
				logger.Printf("detected bun runtime: %s (v%s)", detected[0].Path, detected[0].Version)
			}
		}
	}

	sched := scheduler.New(st, taskRunner, logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := sched.Start(ctx); err != nil {
		logger.Fatalf("start scheduler: %v", err)
	}
	defer sched.Stop()

	spaFS, err := frontend.DistFS()
	if err != nil {
		logger.Fatalf("load embedded frontend: %v", err)
	}

	srv := api.NewServer(st, authMgr, taskRunner, sched, notifier, spaFS, version)
	httpSrv := &http.Server{
		Addr:              *listenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
	}()

	logger.Printf("qdgo %s listening on http://%s (MCP endpoint: /mcp, db: %s)", version, *listenAddr, resolvedDB)
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		logger.Fatalf("http server error: %v", err)
	}
}

func mustOpenStore(dbPath string, logger *log.Logger) *store.Store {
	dir := filepath.Dir(dbPath)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			logger.Fatalf("create db dir %q: %v", dir, err)
		}
	}
	st, err := store.Open(dbPath)
	if err != nil {
		logger.Fatalf("open sqlite db %q: %v", dbPath, err)
	}
	return st
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
