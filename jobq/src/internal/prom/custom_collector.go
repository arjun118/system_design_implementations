package prom

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
)

type CustomCollector struct {
	db               *pgxpool.Pool
	scrapeTimeout    time.Duration
	queueDepthDesc   *prometheus.Desc
	activeLeasesDesc *prometheus.Desc
}

func NewCustomCollector(db *pgxpool.Pool, timeout time.Duration) *CustomCollector {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	return &CustomCollector{
		db:            db,
		scrapeTimeout: timeout,
		queueDepthDesc: prometheus.NewDesc(
			"jobq_queue_depth",
			"Current number of jobs by queue and status.",
			[]string{"queue", "status"},
			nil,
		),
		activeLeasesDesc: prometheus.NewDesc(
			"jobq_active_leases",
			"Current number of unexpired active job leases by queue.",
			[]string{"queue"},
			nil,
		),
	}
}

func (c *CustomCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.queueDepthDesc
	ch <- c.activeLeasesDesc
}

func (c *CustomCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), c.scrapeTimeout)
	defer cancel()
	if c.db == nil {
		c.reportError(ch, fmt.Errorf("custom collector has no database pool"))
		return
	}

	// One statement gives both gauges a consistent database snapshot and one
	// round trip. Depth counts jobs in every status; active leases count only
	// running jobs whose lease is still valid.
	const query = `
		SELECT 'depth' AS metric, queue, status, COUNT(*)::bigint AS value
		FROM jobs
		GROUP BY queue, status
		UNION ALL
		SELECT 'active_leases' AS metric, queue, '' AS status, COUNT(*)::bigint AS value
		FROM jobs
		WHERE status = 'running' AND lease_until > statement_timestamp()
		GROUP BY queue
	`
	rows, err := c.db.Query(ctx, query)
	if err != nil {
		c.reportError(ch, fmt.Errorf("query queue metrics: %w", err))
		return
	}
	defer rows.Close()

	// Buffer until iteration succeeds. A scan/stream error must not leave a
	// partially populated metric family that looks like a valid snapshot.
	metrics := make([]prometheus.Metric, 0)
	for rows.Next() {
		var kind, queue, status string
		var count int64
		if err := rows.Scan(&kind, &queue, &status, &count); err != nil {
			c.reportError(ch, fmt.Errorf("scan queue metrics: %w", err))
			return
		}

		var metric prometheus.Metric
		switch kind {
		case "depth":
			metric, err = prometheus.NewConstMetric(c.queueDepthDesc, prometheus.GaugeValue, float64(count), queue, status)
		case "active_leases":
			metric, err = prometheus.NewConstMetric(c.activeLeasesDesc, prometheus.GaugeValue, float64(count), queue)
		default:
			c.reportError(ch, fmt.Errorf("unexpected queue metric kind %q", kind))
			return
		}
		if err != nil {
			c.reportError(ch, fmt.Errorf("construct queue metric: %w", err))
			return
		}
		metrics = append(metrics, metric)
	}
	if err := rows.Err(); err != nil {
		c.reportError(ch, fmt.Errorf("read queue metrics: %w", err))
		return
	}
	for _, metric := range metrics {
		ch <- metric
	}
}

func (c *CustomCollector) reportError(ch chan<- prometheus.Metric, err error) {
	ch <- prometheus.NewInvalidMetric(c.queueDepthDesc, err)
	ch <- prometheus.NewInvalidMetric(c.activeLeasesDesc, err)
}
