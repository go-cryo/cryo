package model

import "errors"

// Conditions callers branch on (ERR-005): the repository layer maps Kubernetes API errors to them once,
// the controller maps them to status codes.
var (
	ErrNotFound   = errors.New("not found")
	ErrConflict   = errors.New("conflict")
	ErrReferenced = errors.New("still referenced")
	ErrInvalid    = errors.New("invalid")
)
