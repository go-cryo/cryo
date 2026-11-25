package model

import (
	"errors"
	"fmt"
	"strings"
)

// Conditions callers branch on (ERR-005): the repository layer maps Kubernetes API errors to them once,
// the controller maps them to status codes.
var (
	ErrNotFound   = errors.New("not found")
	ErrConflict   = errors.New("conflict")
	ErrReferenced = errors.New("still referenced")
	ErrInvalid    = errors.New("invalid")
	// ErrInProgress is work the controller started and has not finished, such as a repository it is
	// still initializing.
	ErrInProgress = errors.New("in progress")
	// ErrHostMissing is a repository whose host Secret (HOST_REF) does not exist (yet); it is an
	// ErrNotFound, but the repository itself exists.
	ErrHostMissing = fmt.Errorf("the repository's host is missing: %w", ErrNotFound)
)

// ReferencedError is ErrReferenced naming the objects (namespace/name) that still reference the one a
// caller wanted to delete.
type ReferencedError struct {
	References []string
}

func (e *ReferencedError) Error() string {
	return ErrReferenced.Error() + " by " + strings.Join(e.References, ", ")
}

func (e *ReferencedError) Unwrap() error {
	return ErrReferenced
}

// FieldError is ErrInvalid for one field, named by its JSON path such as "s3.stagingVolume".
type FieldError struct {
	Field  string
	Reason string
}

func (e *FieldError) Error() string {
	return e.Field + ": " + e.Reason
}

func (e *FieldError) Unwrap() error {
	return ErrInvalid
}
