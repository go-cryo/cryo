package repository

import (
	"errors"
	"testing"

	"github.com/go-cryo/cryo/internal/model"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestMapError(t *testing.T) {
	secrets := schema.GroupResource{Resource: "secrets"}
	tests := []struct {
		name string
		err  error
		want error
	}{
		{"not found", apierrors.NewNotFound(secrets, "x"), model.ErrNotFound},
		{"already exists", apierrors.NewAlreadyExists(secrets, "x"), model.ErrConflict},
		{"stale resourceVersion", apierrors.NewConflict(secrets, "x", errors.New("modified")), model.ErrConflict},
		{"invalid", apierrors.NewInvalid(schema.GroupKind{Kind: "Secret"}, "x", nil), model.ErrInvalid},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := mapError(test.err)
			if !errors.Is(got, test.want) || !errors.Is(got, test.err) {
				t.Errorf("mapError(%v) = %v, want %v wrapping the original", test.err, got, test.want)
			}
		})
	}
	transport := errors.New("connection refused")
	if got := mapError(transport); !errors.Is(got, transport) || errors.Is(got, model.ErrNotFound) {
		t.Errorf("mapError(transport error) = %v, want it unchanged", got)
	}
	if mapError(nil) != nil {
		t.Error("mapError(nil) != nil")
	}
}
