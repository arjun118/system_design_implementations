package httpapi

import (
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

func (s *Server) setupRoutes(registry *prometheus.Registry) {
	r := chi.NewRouter()

	// global middleware
	r.Use(middleware.RequestID)
	r.Use(s.recoverPanic)
	r.Use(s.logRequest)

	//health
	r.Get("/v1/health", s.Health)

	// producer endpoints
	r.Post("/v1/jobs", s.SubmitJob)
	r.Get("/v1/jobs/{id}", s.GetJobStatus)
	r.Delete("/v1/jobs/{id}", s.CancelJob)
	r.Get("/v1/queues/{name}/stats", s.GetQueueStats)

	// worker endpoints
	r.Post("/v1/jobs/claim", s.Claim)
	r.Post("/v1/jobs/{id}/ack", s.Ack)
	r.Post("/v1/jobs/{id}/nack", s.NAck)
	r.Post("/v1/jobs/{id}/heartbeat", s.ExtendLease)

	// dead-letter endpoints
	r.Post("/v1/jobs/{id}/retry", s.RetryDeadJob)
	r.Get("/v1/queues/{name}/dead-letters", s.GetDeadLetteredJobs)

	r.Handle("/metrics", promhttp.HandlerFor(registry, promhttp.HandlerOpts{}))
	s.router = r
}
