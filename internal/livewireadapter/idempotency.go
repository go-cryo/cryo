package livewireadapter

import (
	"context"
	"sync"
	"time"

	"github.com/govengers/livewire"
)

const (
	// idempotencyRetention is how long an answered key replays; a client retries within seconds.
	idempotencyRetention = 24 * time.Hour
	// idempotencySweepInterval is how often Run drops the records older than the retention.
	idempotencySweepInterval = time.Hour
)

// IdempotencyStore keeps the idempotency records in memory: one replica serves every call, and a
// restart forgets the keys (a retry after it runs again, a create then answers 409).
type IdempotencyStore struct {
	mutex   sync.Mutex
	records map[idempotencyKey]*storedRecord
	now     func() time.Time
}

type idempotencyKey struct {
	owner livewire.Owner
	key   string
}

type storedRecord struct {
	record   livewire.IdempotencyRecord
	reserved time.Time
}

// NewIdempotencyStore returns an empty store.
func NewIdempotencyStore() *IdempotencyStore {
	return &IdempotencyStore{records: map[idempotencyKey]*storedRecord{}, now: time.Now}
}

// Reserve claims key for the owner and mutation inside the call's transaction, whose rollback frees it
// again. A finished key replays its record, one in flight answers InProgress, one of another mutation
// Conflict.
func (s *IdempotencyStore) Reserve(ctx context.Context, owner livewire.Owner, key, mutation string) (*livewire.IdempotencyRecord, bool, error) {
	id := idempotencyKey{owner: owner, key: key}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if stored, exists := s.records[id]; exists {
		switch {
		case stored.record.Mutation != mutation:
			return nil, false, livewire.Conflict()
		case inFlight(&stored.record):
			return nil, false, livewire.InProgress()
		default:
			replayed := stored.record
			return &replayed, true, nil
		}
	}
	reservation := &storedRecord{record: livewire.IdempotencyRecord{Owner: owner, Key: key, Mutation: mutation}, reserved: s.now()}
	if err := onRollback(ctx, func() { s.free(id, reservation) }); err != nil {
		return nil, false, err
	}
	s.records[id] = reservation
	return nil, false, nil
}

// Record stores the answer of a reserved key.
func (s *IdempotencyStore) Record(_ context.Context, record *livewire.IdempotencyRecord) error {
	id := idempotencyKey{owner: record.Owner, key: record.Key}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if stored, exists := s.records[id]; exists {
		stored.record = *record
		return nil
	}
	s.records[id] = &storedRecord{record: *record, reserved: s.now()}
	return nil
}

// Run sweeps the records older than a day every hour until ctx ends; it returns nil then.
func (s *IdempotencyStore) Run(ctx context.Context) error {
	ticker := time.NewTicker(idempotencySweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			s.sweep()
		}
	}
}

func (s *IdempotencyStore) sweep() {
	cutoff := s.now().Add(-idempotencyRetention)
	s.mutex.Lock()
	defer s.mutex.Unlock()
	for id, stored := range s.records {
		if stored.reserved.Before(cutoff) {
			delete(s.records, id)
		}
	}
}

// free removes the reservation of a call that rolled back, unless a later call reserved the key again.
func (s *IdempotencyStore) free(id idempotencyKey, reservation *storedRecord) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.records[id] == reservation {
		delete(s.records, id)
	}
}

// inFlight reports a reserved record whose mutation has not answered yet: it has no status.
func inFlight(record *livewire.IdempotencyRecord) bool {
	return record.Status == 0
}
