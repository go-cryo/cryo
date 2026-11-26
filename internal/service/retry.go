package service

import (
	"fmt"
	"runtime/debug"
	"time"

	wideevent "github.com/govengers/wide-event-logger"
)

// backoff is the wait before retry number attempt (1 is the first retry): base, doubled with every
// further attempt, at most maximum.
func backoff(base, maximum time.Duration, attempt int) time.Duration {
	delay := base
	for range attempt - 1 {
		if delay >= maximum {
			break // doubling on would overflow long before attempt ends
		}
		delay *= 2
	}
	return min(delay, maximum)
}

// recoverFailure turns a panic of a unit of work into the failure of its event, so the unit emits one
// event that carries it (LOG-001) and the panic does not take the controller down (CON-001). Defer it
// directly, after the unit's deferred Emit.
func recoverFailure(we *wideevent.Event, unit string) {
	if recovered := recover(); recovered != nil {
		we.Failure(fmt.Errorf("%s %w: %v\n%s", unit, errPanicked, recovered, debug.Stack()))
	}
}
