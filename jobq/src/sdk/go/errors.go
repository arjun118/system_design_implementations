package jobq

import "errors"

var (
	ErrNoJobAvailable = errors.New("no job available")
	ErrJobNotFound    = errors.New("no job found with that id")

	ErrStaleLeaseToken = errors.New("stale lease token")
	ErrJobNotDead      = errors.New("job is not in dead status")

	ErrQueueAtLimit       = errors.New("queue at limit")
	ErrQueueDepthExceeded = errors.New("queue depth limit exceeded")
	ErrQueueLockTimeout   = errors.New("timed out waiting for queue submit lock")

	ErrPayloadSizeExceeded = errors.New("payload exceeded configured size")
)
