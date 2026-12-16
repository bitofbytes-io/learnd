package server

import (
	"net/http"

	"github.com/drywaters/learnd/internal/config"
	"github.com/drywaters/learnd/internal/handler"
	"github.com/drywaters/learnd/internal/metrics"
	"github.com/drywaters/learnd/internal/middleware"
	"github.com/drywaters/learnd/internal/repository"
	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
)

// Server represents the HTTP server
type Server struct {
	cfg            *config.Config
	entryRepo      *repository.EntryRepository
	db             handler.Pinger
	summaryEnabled bool
}

// New creates a new Server
func New(cfg *config.Config, entryRepo *repository.EntryRepository, db handler.Pinger, summaryEnabled bool) *Server {
	return &Server{
		cfg:            cfg,
		entryRepo:      entryRepo,
		db:             db,
		summaryEnabled: summaryEnabled,
	}
}

// Router returns the configured chi router
func (s *Server) Router() http.Handler {
	r := chi.NewRouter()

	// Middleware
	r.Use(middleware.SecurityHeaders)
	r.Use(chimw.RequestID)
	r.Use(middleware.Logger)
	// Before Recoverer, so a recovered panic is still counted as a 500.
	r.Use(metrics.Middleware)
	r.Use(chimw.Recoverer)

	// Static files
	const staticCacheControl = "public, max-age=86400"
	fileServer := http.FileServer(http.Dir("static"))
	r.Handle("/static/*", withCacheControl(staticCacheControl, http.StripPrefix("/static/", fileServer)))

	// Root-level static files (favicons, manifest, etc.)
	for _, file := range []string{
		"favicon.ico",
		"apple-touch-icon.png",
		"favicon-16x16.png",
		"favicon-32x32.png",
		"android-chrome-192x192.png",
		"android-chrome-512x512.png",
		"site.webmanifest",
	} {
		r.Get("/"+file, serveStaticFile("static/"+file))
	}

	// /health means the process is up; /ready also checks the database.
	r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	r.Get("/ready", handler.NewReadyHandler(s.db).Ready)

	// Auth handlers
	authHandler := handler.NewAuthHandler(s.cfg.APIToken, s.cfg.SecureCookies)
	r.Get("/login", authHandler.LoginPage)
	r.With(middleware.SameOrigin).Post("/login", authHandler.Login)
	r.With(middleware.SameOrigin).Post("/logout", authHandler.Logout)

	// Protected routes
	r.Group(func(r chi.Router) {
		r.Use(middleware.Auth(s.cfg.APIToken, s.cfg.SecureCookies))

		// Entries
		entryHandler := handler.NewEntryHandler(s.entryRepo, s.summaryEnabled, s.cfg.Location)
		r.Get("/", entryHandler.CapturePage)
		r.Post("/api/entries", entryHandler.Create)
		r.Put("/api/entries/{id}", entryHandler.Update)
		r.Delete("/api/entries/{id}", entryHandler.Delete)
		r.Post("/api/entries/retry-failed", entryHandler.RetryFailed)
		r.Post("/api/entries/{id}/refresh-enrichment", entryHandler.RefreshEnrichment)
		r.Post("/api/entries/{id}/refresh-summary", entryHandler.RefreshSummary)
		r.Get("/entries/{id}/status", entryHandler.Status)
		r.Get("/entries/{id}/edit", entryHandler.EditPage)

		// YouTube Takeout uploads come through the same authenticated routes.
		importHandler := handler.NewYouTubeImportHandler(s.entryRepo, s.cfg.APIToken, s.cfg.Location)
		r.Get("/imports/youtube", importHandler.Page)
		r.Post("/imports/youtube", importHandler.Submit)

		// Report handler
		reportHandler := handler.NewReportHandler(s.entryRepo, s.cfg.Location)
		r.Get("/reports", reportHandler.ReportsPage)
		r.Get("/api/reports", reportHandler.GetReport)
		r.Get("/api/reports/export", reportHandler.ExportCSV)
	})

	return r
}

func serveStaticFile(path string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, path)
	}
}

func withCacheControl(cacheControl string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", cacheControl)
		next.ServeHTTP(w, r)
	})
}
