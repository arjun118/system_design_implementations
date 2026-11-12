package httpapi

import (
	"errors"
	"net/http"
	"time"

	"arjun118.github.io/jobq/internal/storage"
)

func (s *Server) SubmitJob(w http.ResponseWriter, r *http.Request) {
	var input SubmitJobRequest
	r.Body = http.MaxBytesReader(w, r.Body, s.config.MaxJobRequestBytes)
	if !s.readJSONAndValidate(w, r, s.config, &input) {
		return
	}
	var runAt time.Time
	if input.RunAt != nil {
		runAt = *input.RunAt
	} else if input.DelaySeconds > 0 {
		runAt = time.Now().Add(time.Duration(input.DelaySeconds) * time.Second)
	}

	jobDetails := &storage.Job{
		Queue:       input.Queue,
		JobType:     input.JobType,
		Payload:     input.Payload,
		Priority:    input.Priority,
		MaxAttempts: input.MaxAttempts,
		RunAt:       runAt,
	}
	err := s.store.CreateJob(r.Context(), jobDetails)
	if err != nil {
		switch {
		case errors.Is(err, storage.ErrQueueDepthExceeded):
			s.errorResponse(w, r, http.StatusTooManyRequests, err.Error())
			return
		case errors.Is(err, storage.ErrQueueLockTimeout):
			s.errorResponse(w, r, http.StatusServiceUnavailable, err.Error())
			return
		default:
			s.serverErrorResponse(w, r, err)
			return
		}
	}
	resp := AcceptJobResponse{
		ID: jobDetails.ID,
	}
	err = s.writeJSON(w, http.StatusCreated, resp, nil)
	if err != nil {
		s.serverErrorResponse(w, r, err)
		return
	}
}
