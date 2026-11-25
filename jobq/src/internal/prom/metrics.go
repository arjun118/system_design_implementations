package prom

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
)

type Metrics struct {
	JobsSubmittedTotal    *prometheus.CounterVec
	JobsCompletedTotal    *prometheus.CounterVec
	JobsFailedTotal       *prometheus.CounterVec
	JobsDeadLetteredTotal *prometheus.CounterVec
	JobDurationSeconds    *prometheus.HistogramVec
	QueueWaitSeconds      *prometheus.HistogramVec
	ClaimsTotal           *prometheus.CounterVec
	JobsClaimedTotal      *prometheus.CounterVec
	LeaseReclaimsTotal    *prometheus.CounterVec
}

func NewRegistry() *prometheus.Registry {
	registry := prometheus.NewRegistry()
	registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
	return registry
}

func NewMetrics(reg prometheus.Registerer) *Metrics {
	m := &Metrics{
		JobsSubmittedTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "jobq_jobs_submitted_total",
			Help: "Total jobs submitted.",
		}, []string{"queue", "job_type"}),
		JobsCompletedTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "jobq_jobs_completed_total",
			Help: "Total jobs completed.",
		}, []string{"queue", "job_type"}),
		JobsFailedTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "jobq_jobs_failed_total",
			Help: "Total failed job attempts.",
		}, []string{"queue", "job_type"}),
		JobsDeadLetteredTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "jobq_jobs_dead_lettered_total",
			Help: "Total jobs moved to the dead-letter state.",
		}, []string{"queue", "job_type"}),
		JobDurationSeconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "jobq_job_duration_seconds",
			Help:    "Time spent executing jobs, in seconds.",
			Buckets: prometheus.ExponentialBuckets(0.01, 2, 16),
		}, []string{"queue", "job_type"}),
		QueueWaitSeconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "jobq_queue_wait_seconds",
			Help:    "Time jobs spend waiting before a worker claims them, in seconds.",
			Buckets: prometheus.ExponentialBuckets(0.01, 2, 20),
		}, []string{"queue"}),
		ClaimsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "jobq_claims_total",
			Help: "Total claim attempts by queue and result.",
		}, []string{"queue", "result"}),
		JobsClaimedTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "jobq_jobs_claimed_total",
			Help: "Total claimed jobs attempts by queue and job type.",
		}, []string{"queue", "job_type"}),
		LeaseReclaimsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "jobq_lease_reclaims_total",
			Help: "Total expired job leases reclaimed.",
		}, []string{"queue"}),
	}

	reg.MustRegister(
		m.JobsSubmittedTotal,
		m.JobsCompletedTotal,
		m.JobsFailedTotal,
		m.JobsDeadLetteredTotal,
		m.JobDurationSeconds,
		m.QueueWaitSeconds,
		m.ClaimsTotal,
		m.LeaseReclaimsTotal,
	)
	return m
}
