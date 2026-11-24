// Package livewireadapter adapts the livewire engine to cryo's Kubernetes-backed state: a Transactor
// whose transactions only collect rollback hooks (the Kubernetes API has no transactions), an
// IdempotencyStore in memory (cryo runs as one replica) and a ChangeFeed fed by the informers.
package livewireadapter

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/govengers/livewire"
)

// Transactor begins the engine's transactions. They hold no lock and isolate nothing: a Kubernetes
// write is visible at once and stays when the transaction rolls back. What a rollback undoes is what
// registered a hook on the transaction's handle, the idempotency reservation of a failed call.
type Transactor struct{}

// NewTransactor returns the Transactor.
func NewTransactor() *Transactor {
	return &Transactor{}
}

// Begin starts a transaction; it never fails.
func (*Transactor) Begin(context.Context, livewire.TransactionDetails) (livewire.Transaction, error) {
	return &transaction{hooks: &rollbackHooks{}}, nil
}

// transaction runs its rollback hooks on Rollback and drops them on Commit.
type transaction struct {
	hooks *rollbackHooks
}

func (t *transaction) Commit(context.Context) error {
	t.hooks.take()
	return nil
}

func (t *transaction) Rollback(context.Context) error {
	for _, hook := range slices.Backward(t.hooks.take()) {
		hook()
	}
	return nil
}

// Handle is the value the engine puts into the unit of work's context: the hooks, which cannot end the
// transaction.
func (t *transaction) Handle() any {
	return t.hooks
}

// rollbackHooks are the undo steps of one transaction, run in reverse order on rollback.
type rollbackHooks struct {
	mutex sync.Mutex
	hooks []func()
}

func (h *rollbackHooks) add(hook func()) {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	h.hooks = append(h.hooks, hook)
}

func (h *rollbackHooks) take() []func() {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	hooks := h.hooks
	h.hooks = nil
	return hooks
}

// errNoTransaction is a store call outside an engine transaction of this package's Transactor.
var errNoTransaction = errors.New("livewireadapter: no transaction of the livewireadapter Transactor in the context")

// onRollback registers hook on the transaction of ctx.
func onRollback(ctx context.Context, hook func()) error {
	hooks, ok := livewire.TransactionFrom(ctx).(*rollbackHooks)
	if !ok {
		return errNoTransaction
	}
	hooks.add(hook)
	return nil
}
