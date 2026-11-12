package storage

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
)

type Job struct {
	ID          uuid.UUID       `json:"id"           db:"id"`
	Queue       string          `json:"queue"        db:"queue"`
	JobType     string          `json:"job_type"     db:"job_type"`
	Payload     json.RawMessage `json:"payload"      db:"payload"`
	Status      string          `json:"status"       db:"status"`
	Priority    int             `json:"priority"     db:"priority"`
	Attempts    int             `json:"attempts"     db:"attempts"`
	MaxAttempts int             `json:"max_attempts" db:"max_attempts"`
	LeaseOwner  *string         `json:"lease_owner" db:"lease_owner"`
	LeaseUntil  *time.Time      `json:"lease_until,omitempty" db:"lease_until"`
	LeaseToken  int             `json:"lease_token,omitempty" db:"lease_token"`
	LastError   *string         `json:"last_error,omitempty" db:"last_error"`
	RunAt       time.Time       `json:"run_at"       db:"run_at"`
	CreatedAt   time.Time       `json:"created_at"   db:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"   db:"updated_at"`
}

type ClaimResult struct {
	Outcome     string           `db:"outcome"`
	ID          *uuid.UUID       `db:"id"`
	Queue       *string          `db:"queue"`
	JobType     *string          `db:"job_type"`
	Payload     *json.RawMessage `db:"payload"`
	Status      *string          `db:"status"`
	Priority    *int             `db:"priority"`
	Attempts    *int             `db:"attempts"`
	MaxAttempts *int             `db:"max_attempts"`
	LeaseOwner  *string          `db:"lease_owner"`
	LeaseUntil  *time.Time       `db:"lease_until"`
	LeaseToken  *int             `db:"lease_token"`
	LastError   *string          `db:"last_error"`
	RunAt       *time.Time       `db:"run_at"`
	CreatedAt   *time.Time       `db:"created_at"`
	UpdatedAt   *time.Time       `db:"updated_at"`
}

func (cr *ClaimResult) ToJob() (*Job, error) {
	if cr == nil ||
		cr.ID == nil ||
		cr.Queue == nil ||
		cr.JobType == nil ||
		cr.Payload == nil ||
		cr.Status == nil ||
		cr.Priority == nil ||
		cr.Attempts == nil ||
		cr.MaxAttempts == nil ||
		cr.LeaseOwner == nil ||
		cr.LeaseUntil == nil ||
		cr.LeaseToken == nil ||
		cr.RunAt == nil ||
		cr.CreatedAt == nil ||
		cr.UpdatedAt == nil {
		return nil, fmt.Errorf("claimed result is missing required job fields")
	}

	return &Job{
		ID:          *cr.ID,
		Queue:       *cr.Queue,
		JobType:     *cr.JobType,
		Payload:     *cr.Payload,
		Status:      *cr.Status,
		Priority:    *cr.Priority,
		Attempts:    *cr.Attempts,
		MaxAttempts: *cr.MaxAttempts,
		LeaseOwner:  cr.LeaseOwner,
		LeaseUntil:  cr.LeaseUntil,
		LeaseToken:  *cr.LeaseToken,
		LastError:   cr.LastError, // Nullable in the jobs table.
		RunAt:       *cr.RunAt,
		CreatedAt:   *cr.CreatedAt,
		UpdatedAt:   *cr.UpdatedAt,
	}, nil
}
