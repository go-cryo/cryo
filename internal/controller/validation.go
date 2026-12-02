package controller

import (
	"context"
	"errors"
	"reflect"
	"strings"

	"github.com/go-playground/validator/v10"
	"github.com/govengers/livewire"
)

// The payloads carry their rules in `check` tags, not livewire's `validate` tags: livewire answers a
// failed `validate` tag with the bare tag name as the field's message ("gte"), which the UI would show
// as it is. validated runs the same validator here and answers readable messages under the same JSON
// paths and the same 400 invalid_request.
// shortcut: the rules are checked in the handler, after the engine's checks; move them back to
// `validate` once livewire lets an application word the messages.
var payloadValidator = newPayloadValidator()

func newPayloadValidator() *validator.Validate {
	payloads := validator.New(validator.WithRequiredStructEnabled())
	payloads.SetTagName("check")
	payloads.RegisterTagNameFunc(func(field reflect.StructField) string {
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			return field.Name
		}
		return name
	})
	return payloads
}

// validated checks the body's `check` tags before handle runs.
func validated[Parameters, Body, Response any](handle func(ctx context.Context, parameters *Parameters, body *Body) (*Response, error)) func(context.Context, *Parameters, *Body) (*Response, error) {
	return func(ctx context.Context, parameters *Parameters, body *Body) (*Response, error) {
		if err := checkPayload(body); err != nil {
			return nil, err
		}
		return handle(ctx, parameters, body)
	}
}

// checkPayload answers livewire.Invalid naming every failed field by its JSON path with a readable
// message, or nil.
func checkPayload(body any) error {
	err := payloadValidator.Struct(body)
	var failures validator.ValidationErrors
	if !errors.As(err, &failures) {
		return err // nil, or a payload type the validator cannot check: a programming error, answered 500
	}
	fields := make(map[string]string, len(failures))
	for _, failure := range failures {
		_, path, _ := strings.Cut(failure.Namespace(), ".") // the namespace starts with the payload type
		fields[path] = failureMessage(failure.Tag(), failure.Param())
	}
	return livewire.Invalid(fields)
}

// failureMessage words a failed rule for the person who filled the form.
func failureMessage(tag, parameter string) string {
	switch tag {
	case "required":
		return "is required"
	case "oneof":
		return "must be one of " + strings.Join(strings.Fields(parameter), ", ")
	case "gte":
		return "must be at least " + parameter
	case "lte":
		return "must be at most " + parameter
	default:
		return "is invalid"
	}
}
