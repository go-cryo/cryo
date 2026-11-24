package controller

import (
	"errors"

	"github.com/govengers/livewire"

	"github.com/go-cryo/cryo/internal/model"
)

// responseError maps the domain's errors to livewire's refusals in one place (API-002): every
// *model.FieldError in the chain becomes a named field of one 400, the other sentinels their status.
// Any other error stays as it is: an *auth.Error answers its kind, the rest a 500 without its text.
func responseError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, model.ErrInvalid):
		return livewire.Invalid(invalidFields(err))
	case errors.Is(err, model.ErrNotFound):
		return livewire.NotFound()
	case errors.Is(err, model.ErrConflict), errors.Is(err, model.ErrReferenced):
		return livewire.Conflict()
	case errors.Is(err, model.ErrInProgress):
		return livewire.InProgress()
	default:
		return err
	}
}

// invalidFields collects the field and reason of every *model.FieldError in err's tree, also the ones
// errors.Join combined; nil when no field is named.
func invalidFields(err error) map[string]string {
	var fields map[string]string
	var walk func(error)
	walk = func(current error) {
		switch unwrapped := current.(type) { //nolint:errorlint // walks the tree node by node to see every joined error
		case *model.FieldError:
			if fields == nil {
				fields = map[string]string{}
			}
			fields[unwrapped.Field] = unwrapped.Reason
		case interface{ Unwrap() []error }:
			for _, child := range unwrapped.Unwrap() {
				walk(child)
			}
		case interface{ Unwrap() error }:
			walk(unwrapped.Unwrap())
		}
	}
	walk(err)
	return fields
}
