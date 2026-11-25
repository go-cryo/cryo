package repository

import (
	"context"
	"errors"
	"fmt"

	cryokubernetes "github.com/go-cryo/cryo/internal/kubernetes"
	"github.com/go-cryo/cryo/internal/model"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

const hostSelector = cryokubernetes.LabelRepositoryHost + "=true"

// Data keys of a host Secret; every other key is a credential too.
const (
	keyBaseURL            = "BASE_URL"
	keyAWSAccessKeyID     = "AWS_ACCESS_KEY_ID"
	keyAWSSecretAccessKey = "AWS_SECRET_ACCESS_KEY" //nolint:gosec // G101: the name of a Secret data key, not a credential
	keyAWSDefaultRegion   = "AWS_DEFAULT_REGION"
)

// HostRepositoryOptions configures a HostRepository.
type HostRepositoryOptions struct {
	ClientSet kubernetes.Interface // required
	Namespace string               // the watched namespace; empty lists every namespace
}

// HostRepository stores hosts as labeled Secrets: BASE_URL plus the backend credentials.
type HostRepository struct {
	clientSet kubernetes.Interface
	namespace string
}

// NewHostRepository builds the repository from options.
func NewHostRepository(options *HostRepositoryOptions) (*HostRepository, error) {
	if options == nil || options.ClientSet == nil {
		return nil, errors.New("host repository: ClientSet is required")
	}
	return &HostRepository{clientSet: options.ClientSet, namespace: options.Namespace}, nil
}

// List returns every host of the watched namespace. Secrets without BASE_URL are left out and recorded on
// the wide event.
func (r *HostRepository) List(ctx context.Context) ([]*model.Host, error) {
	secrets, err := r.clientSet.CoreV1().Secrets(r.namespace).List(ctx, metav1.ListOptions{LabelSelector: hostSelector})
	if err != nil {
		return nil, fmt.Errorf("listing repository host secrets: %w", mapError(err))
	}
	hosts := make([]*model.Host, 0, len(secrets.Items))
	skipped, firstError := 0, error(nil)
	for index := range secrets.Items {
		host, err := toHost(&secrets.Items[index])
		if err != nil {
			skipped++
			if firstError == nil {
				firstError = err
			}
			continue
		}
		hosts = append(hosts, host)
	}
	recordSkipped(ctx, "hosts", skipped, firstError)
	return hosts, nil
}

// Get returns one host with its credentials.
func (r *HostRepository) Get(ctx context.Context, namespace, name string) (*model.Host, error) {
	namespace = targetNamespace(namespace, r.namespace)
	secret, err := r.clientSet.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("getting repository host secret %s/%s: %w", namespace, name, mapError(err))
	}
	return toHost(secret)
}

// Create stores a new host; empty credentials are left out of the Secret.
func (r *HostRepository) Create(ctx context.Context, input *model.CreateHostInput) (*model.Host, error) {
	namespace := targetNamespace(input.Namespace, r.namespace)
	data := map[string][]byte{keyBaseURL: []byte(input.BaseURL)}
	setIfNotEmpty(data, keyAWSAccessKeyID, input.AWSAccessKeyID)
	setIfNotEmpty(data, keyAWSSecretAccessKey, input.AWSSecretAccessKey)
	setIfNotEmpty(data, keyAWSDefaultRegion, input.AWSDefaultRegion)
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      input.Name,
			Namespace: namespace,
			Labels:    map[string]string{cryokubernetes.LabelRepositoryHost: "true"},
		},
		Type: corev1.SecretTypeOpaque,
		Data: data,
	}
	created, err := r.clientSet.CoreV1().Secrets(namespace).Create(ctx, secret, metav1.CreateOptions{})
	if err != nil {
		return nil, fmt.Errorf("creating repository host secret %s/%s: %w", namespace, input.Name, mapError(err))
	}
	return toHost(created)
}

// Update changes the non-empty values of input, guarded by the read resourceVersion (DAT-008).
func (r *HostRepository) Update(ctx context.Context, namespace, name string, input *model.UpdateHostInput) (*model.Host, error) {
	namespace = targetNamespace(namespace, r.namespace)
	secret, err := r.clientSet.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("getting repository host secret %s/%s: %w", namespace, name, mapError(err))
	}
	if secret.Data == nil {
		secret.Data = map[string][]byte{}
	}
	setIfNotEmpty(secret.Data, keyBaseURL, input.BaseURL)
	setIfNotEmpty(secret.Data, keyAWSAccessKeyID, input.AWSAccessKeyID)
	setIfNotEmpty(secret.Data, keyAWSSecretAccessKey, input.AWSSecretAccessKey)
	setIfNotEmpty(secret.Data, keyAWSDefaultRegion, input.AWSDefaultRegion)
	if input.ClearAWSCredentials {
		delete(secret.Data, keyAWSAccessKeyID)
		delete(secret.Data, keyAWSSecretAccessKey)
	}
	if input.ClearAWSDefaultRegion {
		delete(secret.Data, keyAWSDefaultRegion)
	}

	updated, err := r.clientSet.CoreV1().Secrets(namespace).Update(ctx, secret, metav1.UpdateOptions{})
	if err != nil {
		return nil, fmt.Errorf("updating repository host secret %s/%s: %w", namespace, name, mapError(err))
	}
	return toHost(updated)
}

// Delete removes the host's Secret. Whether repositories still reference it is the caller's check.
func (r *HostRepository) Delete(ctx context.Context, namespace, name string) error {
	namespace = targetNamespace(namespace, r.namespace)
	if err := r.clientSet.CoreV1().Secrets(namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil {
		return fmt.Errorf("deleting repository host secret %s/%s: %w", namespace, name, mapError(err))
	}
	return nil
}

func toHost(secret *corev1.Secret) (*model.Host, error) {
	data := stringData(secret)
	baseURL := data[keyBaseURL]
	if baseURL == "" {
		return nil, fmt.Errorf("secret %s/%s is missing %s: %w", secret.Namespace, secret.Name, keyBaseURL, model.ErrInvalid)
	}
	return &model.Host{
		Name:             secret.Name,
		Namespace:        secret.Namespace,
		Type:             model.InferBackendType(baseURL),
		BaseURL:          baseURL,
		AWSDefaultRegion: data[keyAWSDefaultRegion],
		Credentials:      data,
	}, nil
}
