package livewireadapter

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/govengers/livewire"
	"github.com/stretchr/testify/require"
)

// begin starts a transaction and answers it with the context a store call runs on.
func begin(t *testing.T) (livewire.Transaction, context.Context) {
	t.Helper()
	transaction, err := NewTransactor().Begin(t.Context(), livewire.TransactionDetails{})
	require.NoError(t, err)
	return transaction, livewire.WithTransaction(t.Context(), transaction.Handle())
}

var alice = livewire.Owner{Key: "password:alice"}

func TestIdempotencyStoreReplaysAnsweredKeys(t *testing.T) {
	t.Parallel()
	store := NewIdempotencyStore()
	transaction, ctx := begin(t)
	record, replay, err := store.Reserve(ctx, alice, "key", "createHost")
	require.NoError(t, err)
	require.False(t, replay)
	require.Nil(t, record)

	// a second call with the key while the first runs
	_, inFlight := begin(t)
	_, _, err = store.Reserve(inFlight, alice, "key", "createHost")
	requireRefusal(t, err, http.StatusConflict, livewire.CodeInProgress)

	answer := &livewire.IdempotencyRecord{Owner: alice, Key: "key", Mutation: "createHost", Status: http.StatusCreated, Response: []byte(`{"id":"cryo/backups"}`)}
	require.NoError(t, store.Record(ctx, answer))
	require.NoError(t, transaction.Commit(ctx))

	_, retry := begin(t)
	record, replay, err = store.Reserve(retry, alice, "key", "createHost")
	require.NoError(t, err)
	require.True(t, replay)
	require.Equal(t, answer, record)

	_, other := begin(t)
	_, _, err = store.Reserve(other, alice, "key", "deleteHost")
	requireRefusal(t, err, http.StatusConflict, livewire.CodeConflict)

	// another owner's key is a fresh key
	_, bob := begin(t)
	_, replay, err = store.Reserve(bob, livewire.Owner{Key: "password:bob"}, "key", "createHost")
	require.NoError(t, err)
	require.False(t, replay)
}

func TestIdempotencyStoreFreesTheKeyOfARolledBackCall(t *testing.T) {
	t.Parallel()
	store := NewIdempotencyStore()
	transaction, ctx := begin(t)
	_, _, err := store.Reserve(ctx, alice, "key", "createHost")
	require.NoError(t, err)
	require.NoError(t, transaction.Rollback(ctx))

	_, retry := begin(t)
	_, replay, err := store.Reserve(retry, alice, "key", "createHost")
	require.NoError(t, err, "the failed call's reservation is gone")
	require.False(t, replay)
}

func TestIdempotencyStoreNeedsItsTransaction(t *testing.T) {
	t.Parallel()
	_, _, err := NewIdempotencyStore().Reserve(t.Context(), alice, "key", "createHost")
	require.ErrorIs(t, err, errNoTransaction)
}

func TestIdempotencyStoreSweepsOldRecords(t *testing.T) {
	t.Parallel()
	store := NewIdempotencyStore()
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return now }
	transaction, ctx := begin(t)
	_, _, err := store.Reserve(ctx, alice, "old", "createHost")
	require.NoError(t, err)
	require.NoError(t, store.Record(ctx, &livewire.IdempotencyRecord{Owner: alice, Key: "old", Mutation: "createHost", Status: http.StatusCreated}))
	require.NoError(t, transaction.Commit(ctx))

	now = now.Add(idempotencyRetention - time.Minute)
	store.sweep()
	require.Len(t, store.records, 1, "younger than the retention")
	now = now.Add(2 * time.Minute)
	store.sweep()
	require.Empty(t, store.records)
}

func TestRollbackRunsTheHooksInReverseAndCommitDropsThem(t *testing.T) {
	t.Parallel()
	var order []int
	transaction, ctx := begin(t)
	for step := range 3 {
		require.NoError(t, onRollback(ctx, func() { order = append(order, step) }))
	}
	require.NoError(t, transaction.Rollback(ctx))
	require.Equal(t, []int{2, 1, 0}, order)

	committed, ctx := begin(t)
	require.NoError(t, onRollback(ctx, func() { t.Fatal("a committed transaction runs no hook") }))
	require.NoError(t, committed.Commit(ctx))
	require.NoError(t, committed.Rollback(ctx), "the hooks are gone after the commit")
}

func requireRefusal(t *testing.T, err error, status int, code livewire.Code) {
	t.Helper()
	var refusal *livewire.Error
	require.True(t, errors.As(err, &refusal), "%v", err)
	require.Equal(t, status, refusal.Status())
	require.Equal(t, code, refusal.Body().Code)
}
