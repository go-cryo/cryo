package repository

import (
	"bytes"
	"encoding/base64"
	"errors"
	"testing"

	"github.com/go-cryo/cryo/internal/model"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func newTestSessionKeys(t *testing.T, clientset *fake.Clientset, namespace string) *SessionKeyRepository {
	t.Helper()
	keys, err := NewSessionKeyRepository(&SessionKeyRepositoryOptions{ClientSet: clientset, Namespace: namespace, SecretName: "cryo-session-keys"})
	if err != nil {
		t.Fatalf("NewSessionKeyRepository: %v", err)
	}
	return keys
}

func TestSessionKeyRepositoryGeneratesThenReloads(t *testing.T) {
	clientset := fake.NewClientset()
	keys := newTestSessionKeys(t, clientset, "cryo")

	key, err := keys.EncryptionKey(t.Context())
	if err != nil || len(key) != 32 {
		t.Fatalf("first EncryptionKey = %d bytes, %v", len(key), err)
	}
	if _, err := clientset.CoreV1().Secrets("cryo").Get(t.Context(), "cryo-session-keys", metav1.GetOptions{}); err != nil {
		t.Fatalf("session key Secret not stored: %v", err)
	}
	// A regenerated key would log everyone out on every restart.
	reloaded, err := keys.EncryptionKey(t.Context())
	if err != nil || !bytes.Equal(key, reloaded) {
		t.Fatalf("reloaded key differs (%v)", err)
	}
}

func TestSessionKeyRepositoryReadsTheLegacySecret(t *testing.T) {
	encryptionKey := bytes.Repeat([]byte{1, 2}, 16)
	legacy := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "cryo-session-keys", Namespace: "default"},
		Data: map[string][]byte{
			"SESSION_SIGNING_KEY":    []byte(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{3, 4}, 32))),
			"SESSION_ENCRYPTION_KEY": []byte(base64.StdEncoding.EncodeToString(encryptionKey)),
		},
	}
	keys := newTestSessionKeys(t, fake.NewClientset(legacy), "")

	key, err := keys.EncryptionKey(t.Context())
	if err != nil || !bytes.Equal(key, encryptionKey) {
		t.Fatalf("EncryptionKey = %x, %v, want the stored key", key, err)
	}
}

func TestSessionKeyRepositoryRefusesAnInvalidKey(t *testing.T) {
	invalid := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "cryo-session-keys", Namespace: "cryo"},
		Data:       map[string][]byte{"SESSION_ENCRYPTION_KEY": []byte(base64.StdEncoding.EncodeToString(make([]byte, 16)))},
	}
	keys := newTestSessionKeys(t, fake.NewClientset(invalid), "cryo")

	if _, err := keys.EncryptionKey(t.Context()); !errors.Is(err, model.ErrInvalid) {
		t.Fatalf("a 16 byte key: %v, want ErrInvalid", err)
	}
}
