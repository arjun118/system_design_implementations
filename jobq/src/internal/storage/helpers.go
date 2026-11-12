package storage

import (
	"crypto/sha256"
	"encoding/binary"
)

func (s *Store) advisoryKey(operation, queue string) int64 {
	input := "jobs:v1:" + operation + ":" + queue
	sum := sha256.Sum256([]byte(input))
	return int64(binary.BigEndian.Uint64(sum[:8]))
}
