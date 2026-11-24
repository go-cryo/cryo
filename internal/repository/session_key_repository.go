package repository

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"

	cryokubernetes "github.com/go-cryo/cryo/internal/kubernetes"
	"github.com/go-cryo/cryo/internal/model"
	"github.com/govengers/auth/session"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// keySessionEncryption is the Secret key of the session encryption key, base64 of 32 random bytes. Secrets
// from before v1.0.0 also hold SESSION_SIGNING_KEY, which is no longer read.
const keySessionEncryption = "SESSION_ENCRYPTION_KEY"

// SessionKeyRepositoryOptions configures a SessionKeyRepository.
type SessionKeyRepositoryOptions struct {
	ClientSet  kubernetes.Interface // required
	Namespace  string               // where the Secret lives; empty means "default"
	SecretName string               // required
}

// SessionKeyRepository keeps the session encryption key in one Secret, generated on first use, so sessions
// survive a change of the controller's configuration.
type SessionKeyRepository struct {
	clientSet  kubernetes.Interface
	namespace  string
	secretName string
}

// NewSessionKeyRepository builds the repository from options.
func NewSessionKeyRepository(options *SessionKeyRepositoryOptions) (*SessionKeyRepository, error) {
	if options == nil || options.ClientSet == nil || options.SecretName == "" {
		return nil, errors.New("session key repository: ClientSet and SecretName are required")
	}
	return &SessionKeyRepository{
		clientSet:  options.ClientSet,
		namespace:  targetNamespace(options.Namespace, ""),
		secretName: options.SecretName,
	}, nil
}

// EncryptionKey returns the stored key, creating the Secret with a new random key when it does not exist.
func (r *SessionKeyRepository) EncryptionKey(ctx context.Context) ([]byte, error) {
	secret, err := r.clientSet.CoreV1().Secrets(r.namespace).Get(ctx, r.secretName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return r.create(ctx)
	}
	if err != nil {
		return nil, fmt.Errorf("getting session key secret %s: %w", r.secretName, mapError(err))
	}
	key, err := session.ParseKey(string(secret.Data[keySessionEncryption]))
	if err != nil {
		return nil, fmt.Errorf("session key secret %s: %w: %s: %w", r.secretName, model.ErrInvalid, keySessionEncryption, err)
	}
	return key, nil
}

func (r *SessionKeyRepository) create(ctx context.Context) ([]byte, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("generating session encryption key: %w", err)
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      r.secretName,
			Namespace: r.namespace,
			Labels:    map[string]string{cryokubernetes.LabelAuthSessionKeys: "true"},
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{keySessionEncryption: []byte(base64.StdEncoding.EncodeToString(key))},
	}
	if _, err := r.clientSet.CoreV1().Secrets(r.namespace).Create(ctx, secret, metav1.CreateOptions{}); err != nil {
		return nil, fmt.Errorf("creating session key secret %s: %w", r.secretName, mapError(err))
	}
	return key, nil
}
