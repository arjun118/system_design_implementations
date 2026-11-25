package storage

import (
	"fmt"

	"arjun118.github.io/jobq/internal/config"
	"arjun118.github.io/jobq/internal/infra"
	"arjun118.github.io/jobq/internal/prom"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Store struct {
	pool    *pgxpool.Pool
	config  *config.Config
	metrics *prom.Metrics
}

func NewStore(cfg *config.Config, metrics *prom.Metrics) (*Store, error) {
	pool, err := infra.NewPgPool(cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to initiate db pool, %w", err)
	}
	return &Store{
		pool:    pool,
		config:  cfg,
		metrics: metrics,
	}, nil
}

func (s *Store) Close() {
	if s.pool != nil {
		s.pool.Close()
	}
}

func (s *Store) Pool() *pgxpool.Pool {
	return s.pool
}
