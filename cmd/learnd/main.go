package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/drywaters/learnd/internal/config"
	"github.com/drywaters/learnd/internal/enricher"
	"github.com/drywaters/learnd/internal/metrics"
	"github.com/drywaters/learnd/internal/migrate"
	"github.com/drywaters/learnd/internal/repository"
	"github.com/drywaters/learnd/internal/server"
	"github.com/drywaters/learnd/internal/summarizer"
	"github.com/drywaters/learnd/internal/worker"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	version  = "dev"
	revision = "unknown"
)

func main() {
	if err := run(); err != nil {
		slog.Error("application error", "error", err)
		os.Exit(1)
	}
}

func run() error {
	// Load configuration
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	// Set up logging
	logLevel := slog.LevelInfo
	switch cfg.LogLevel {
	case "debug":
		logLevel = slog.LevelDebug
	case "warn":
		logLevel = slog.LevelWarn
	case "error":
		logLevel = slog.LevelError
	}
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel}))
	slog.SetDefault(logger)

	slog.Info("starting learnd", "port", cfg.Port, "version", version, "revision", revision)

	// Install signal handling before connecting or running migrations.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Bound initial connection establishment separately from migrations.
	connectCtx, cancelConnect := context.WithTimeout(ctx, 10*time.Second)
	defer cancelConnect()
	pool, err := pgxpool.New(connectCtx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("failed to connect to database: %w", err)
	}
	defer pool.Close()

	// Verify database connection
	if err := pool.Ping(connectCtx); err != nil {
		return fmt.Errorf("failed to ping database: %w", err)
	}
	cancelConnect()
	slog.Info("connected to database")

	// Apply pending migrations before serving. A failure exits the process, so
	// the new task never becomes healthy and the rollout stops.
	if err := migrate.Apply(ctx, pool, logger); err != nil {
		return fmt.Errorf("failed to apply migrations: %w", err)
	}

	// Initialize repositories
	entryRepo := repository.NewEntryRepository(pool)
	summaryCacheRepo := repository.NewSummaryCacheRepository(pool)

	// Initialize enrichers
	webEnricher := enricher.NewWebEnricher()
	enrichRegistry := enricher.NewRegistry(webEnricher)

	// Register YouTube enricher if API key is available
	if cfg.YouTubeAPIKey != "" {
		youtubeEnricher := enricher.NewYouTubeEnricher(cfg.YouTubeAPIKey)
		enrichRegistry.Register(youtubeEnricher)
		slog.Info("YouTube enricher enabled")
	} else {
		slog.Warn("YouTube API key not configured, YouTube enrichment disabled")
	}

	// Register podcast enricher
	podcastEnricher := enricher.NewPodcastEnricher()
	enrichRegistry.Register(podcastEnricher)

	// Initialize summarizer
	var sum summarizer.Summarizer
	if cfg.GeminiAPIKey != "" {
		gemini, err := summarizer.NewGeminiSummarizerWithModel(ctx, cfg.GeminiAPIKey, cfg.GeminiModel)
		if err != nil {
			slog.Warn("failed to initialize Gemini summarizer", "error", err)
		} else {
			sum = gemini
			slog.Info("Gemini summarizer enabled", "model", gemini.Model())
		}
	} else {
		slog.Warn("Gemini API key not configured, summarization disabled")
	}

	// Initialize and start background worker
	bgWorker := worker.New(entryRepo, summaryCacheRepo, enrichRegistry, sum, worker.Config{
		Interval:  10 * time.Second,
		BatchSize: 5,
	})
	bgWorker.Start(ctx)

	// Create server
	srv := server.New(cfg, entryRepo, pool, sum != nil)

	// Start HTTP server
	httpServer := &http.Server{
		Addr:         ":" + cfg.Port,
		Handler:      srv.Router(),
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	// Bind the public port before the metrics listener, so a METRICS_ADDR that
	// collides with PORT costs metrics rather than the app.
	publicListener, err := net.Listen("tcp", httpServer.Addr)
	if err != nil {
		bgWorker.Stop()
		return fmt.Errorf("server error: %w", err)
	}

	// The metrics listener is internal-only and optional: it is never mounted on
	// the public router, and a bind failure is logged without stopping learnd.
	metricsServer := metrics.Start(cfg.MetricsAddr, metrics.NewRegistry(metrics.NewPoolCollector(pool)))
	// Runs after the public server has shut down and before the pool closes.
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := metricsServer.Shutdown(shutdownCtx); err != nil {
			slog.Warn("metrics listener shutdown", "error", err)
		}
	}()

	serveErr := make(chan error, 1)
	go func() {
		slog.Info("server listening", "addr", httpServer.Addr)
		if err := httpServer.Serve(publicListener); err != nil && err != http.ErrServerClosed {
			serveErr <- err
		}
	}()

	select {
	case err := <-serveErr:
		bgWorker.Stop()
		return fmt.Errorf("server error: %w", err)
	case <-ctx.Done():
	}
	slog.Info("shutting down...")

	// Stop background worker
	bgWorker.Stop()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("server shutdown error: %w", err)
	}

	slog.Info("server stopped")
	return nil
}
