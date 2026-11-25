package httpapi

import (
	"net/http"

	"arjun118.github.io/jobq/internal/config"
	"arjun118.github.io/jobq/internal/prom"
	"arjun118.github.io/jobq/internal/storage"
	"github.com/go-chi/chi/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog"
)

type Server struct {
	logger  zerolog.Logger
	store   *storage.Store
	metrics *prom.Metrics
	router  chi.Router
	config  *config.Config
}

func NewServer(logger zerolog.Logger, store *storage.Store, cfg *config.Config, metrics *prom.Metrics, registry *prometheus.Registry) *Server {
	s := &Server{
		logger:  logger,
		store:   store,
		config:  cfg,
		metrics: metrics,
	}
	s.setupRoutes(registry)
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.router.ServeHTTP(w, r)
}
