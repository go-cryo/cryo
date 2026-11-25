package service

import (
	"fmt"
	"runtime/debug"
	"time"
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

// afterFunc runs work on a timer's goroutine after delay. A panic in work goes to panicked instead of
// taking the controller down (CON-001).
func afterFunc(delay time.Duration, work func(), panicked func(err error)) *time.Timer {
	return time.AfterFunc(delay, func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				panicked(fmt.Errorf("panicked: %v\n%s", recovered, debug.Stack()))
			}
		}()
		work()
	})
}
