// Package repository is the persistence layer: every read and write of cryo's state, which lives in
// labeled Kubernetes Secrets, ConfigMaps and batch Jobs, goes through one repository per business object.
package repository

import (
	"context"
	"fmt"

	"github.com/go-cryo/cryo/internal/model"
	wideevent "github.com/govengers/wide-event-logger"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// fallbackNamespace is where objects go when neither the request nor the controller names a namespace.
const fallbackNamespace = "default"

// mapError maps a Kubernetes API error to the model sentinel callers branch on (DAT-004), keeping the
// original error in the chain.
func mapError(err error) error {
	switch {
	case err == nil:
		return nil
	case apierrors.IsNotFound(err):
		return fmt.Errorf("%w: %w", model.ErrNotFound, err)
	case apierrors.IsAlreadyExists(err), apierrors.IsConflict(err):
		return fmt.Errorf("%w: %w", model.ErrConflict, err)
	case apierrors.IsInvalid(err):
		return fmt.Errorf("%w: %w", model.ErrInvalid, err)
	default:
		return err
	}
}

// targetNamespace picks the requested namespace, else the watched one, else the fallback.
func targetNamespace(requested, watched string) string {
	if requested != "" {
		return requested
	}
	if watched != "" {
		return watched
	}
	return fallbackNamespace
}

// stringData returns the Secret's data as strings.
func stringData(secret *corev1.Secret) map[string]string {
	data := make(map[string]string, len(secret.Data))
	for key, value := range secret.Data {
		data[key] = string(value)
	}
	return data
}

// recordSkipped notes on the request's wide event how many objects a list left out because they could
// not be read, and why the first one failed (LOG-006).
func recordSkipped(ctx context.Context, objects string, skipped int, firstError error) {
	if skipped == 0 {
		return
	}
	wideevent.FromContext(ctx).
		Int("kubernetes.skipped."+objects, skipped).
		Err("kubernetes.skipped."+objects+"_error", firstError)
}
