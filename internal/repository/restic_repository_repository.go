package repository

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"

	cryokubernetes "github.com/go-cryo/cryo/internal/kubernetes"
	"github.com/go-cryo/cryo/internal/model"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

const resticRepositorySelector = cryokubernetes.LabelRepository + "=true"

// Data keys of a repository Secret. The legacy format carries RESTIC_REPOSITORY and the backend
// credentials itself instead of HOST_REF and PATH.
const (
	keyHostRef          = "HOST_REF"
	keyPath             = "PATH"
	keyResticPassword   = "RESTIC_PASSWORD"
	keyResticRepository = "RESTIC_REPOSITORY"
)

// hostReader resolves a repository's HOST_REF.
type hostReader interface {
	List(ctx context.Context) ([]*model.Host, error)
	Get(ctx context.Context, namespace, name string) (*model.Host, error)
}

// ResticRepositoryRepositoryOptions configures a ResticRepositoryRepository.
type ResticRepositoryRepositoryOptions struct {
	ClientSet kubernetes.Interface // required
	Namespace string               // the watched namespace; empty lists every namespace
	Hosts     hostReader           // required, resolves HOST_REF
}

// ResticRepositoryRepository stores restic repositories as labeled Secrets and resolves each against its
// host into the URL and credentials restic runs with.
type ResticRepositoryRepository struct {
	clientSet kubernetes.Interface
	namespace string
	hosts     hostReader
}

func NewResticRepositoryRepository(options *ResticRepositoryRepositoryOptions) (*ResticRepositoryRepository, error) {
	if options == nil || options.ClientSet == nil || options.Hosts == nil {
		return nil, errors.New("restic repository repository: ClientSet and Hosts are required")
	}
	return &ResticRepositoryRepository{clientSet: options.ClientSet, namespace: options.Namespace, hosts: options.Hosts}, nil
}

// List returns every repository of the watched namespace. Secrets that do not resolve are left out and
// recorded on the wide event.
func (r *ResticRepositoryRepository) List(ctx context.Context) ([]*model.ResticRepository, error) {
	secrets, err := r.clientSet.CoreV1().Secrets(r.namespace).List(ctx, metav1.ListOptions{LabelSelector: resticRepositorySelector})
	if err != nil {
		return nil, fmt.Errorf("listing repository secrets: %w", mapError(err))
	}
	hosts, err := r.hosts.List(ctx)
	if err != nil {
		return nil, err
	}
	listed := make(map[string]*model.Host, len(hosts))
	for _, host := range hosts {
		listed[host.Namespace+"/"+host.Name] = host
	}
	repositories := make([]*model.ResticRepository, 0, len(secrets.Items))
	skipped, firstError := 0, error(nil)
	for index := range secrets.Items {
		resticRepository, err := r.resolve(ctx, &secrets.Items[index], listed)
		if err != nil {
			skipped++
			if firstError == nil {
				firstError = err
			}
			continue
		}
		repositories = append(repositories, resticRepository)
	}
	recordSkipped(ctx, "repositories", skipped, firstError)
	return repositories, nil
}

// Get returns one repository, resolved against its host.
func (r *ResticRepositoryRepository) Get(ctx context.Context, namespace, name string) (*model.ResticRepository, error) {
	namespace = targetNamespace(namespace, r.namespace)
	secret, err := r.clientSet.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("getting repository secret %s/%s: %w", namespace, name, mapError(err))
	}
	return r.resolve(ctx, secret, nil)
}

// Create stores a new repository on a host.
func (r *ResticRepositoryRepository) Create(ctx context.Context, input *model.CreateResticRepositoryInput) (*model.ResticRepository, error) {
	namespace := targetNamespace(input.Namespace, r.namespace)
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      input.Name,
			Namespace: namespace,
			Labels:    map[string]string{cryokubernetes.LabelRepository: "true"},
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{
			keyHostRef:        []byte(input.HostRef),
			keyPath:           []byte(input.Path),
			keyResticPassword: []byte(input.ResticPassword),
		},
	}
	created, err := r.clientSet.CoreV1().Secrets(namespace).Create(ctx, secret, metav1.CreateOptions{})
	if err != nil {
		return nil, fmt.Errorf("creating repository secret %s/%s: %w", namespace, input.Name, mapError(err))
	}
	return r.resolve(ctx, created, nil)
}

// Update changes the non-empty values of input. The write carries the read resourceVersion, so a
// concurrent change fails with model.ErrConflict instead of being overwritten (DAT-008).
func (r *ResticRepositoryRepository) Update(ctx context.Context, namespace, name string, input *model.UpdateResticRepositoryInput) (*model.ResticRepository, error) {
	namespace = targetNamespace(namespace, r.namespace)
	secret, err := r.clientSet.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("getting repository secret %s/%s: %w", namespace, name, mapError(err))
	}
	if secret.Data == nil {
		secret.Data = map[string][]byte{}
	}
	setIfNotEmpty(secret.Data, keyHostRef, input.HostRef)
	setIfNotEmpty(secret.Data, keyPath, input.Path)
	setIfNotEmpty(secret.Data, keyResticPassword, input.ResticPassword)

	updated, err := r.clientSet.CoreV1().Secrets(namespace).Update(ctx, secret, metav1.UpdateOptions{})
	if err != nil {
		return nil, fmt.Errorf("updating repository secret %s/%s: %w", namespace, name, mapError(err))
	}
	return r.resolve(ctx, updated, nil)
}

// Delete removes the repository's Secret; the restic data stays on the host.
func (r *ResticRepositoryRepository) Delete(ctx context.Context, namespace, name string) error {
	namespace = targetNamespace(namespace, r.namespace)
	if err := r.clientSet.CoreV1().Secrets(namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil {
		return fmt.Errorf("deleting repository secret %s/%s: %w", namespace, name, mapError(err))
	}
	return nil
}

// resolve reads the repository from its Secret; a host reference is looked up in listed first (List reads
// every host once) and read on its own when it is not there, such as a host of another namespace.
func (r *ResticRepositoryRepository) resolve(ctx context.Context, secret *corev1.Secret, listed map[string]*model.Host) (*model.ResticRepository, error) {
	data := stringData(secret)
	switch {
	case data[keyHostRef] != "":
		return r.resolveViaHost(ctx, secret, data, listed)
	case data[keyResticRepository] != "":
		url := data[keyResticRepository]
		return &model.ResticRepository{
			Name:        secret.Name,
			Namespace:   secret.Namespace,
			Type:        model.InferBackendType(url),
			URL:         url,
			Credentials: data,
		}, nil
	default:
		return nil, fmt.Errorf("secret %s/%s has neither %s nor %s: %w", secret.Namespace, secret.Name, keyHostRef, keyResticRepository, model.ErrInvalid)
	}
}

func (r *ResticRepositoryRepository) resolveViaHost(ctx context.Context, secret *corev1.Secret, data map[string]string, listed map[string]*model.Host) (*model.ResticRepository, error) {
	hostRef := data[keyHostRef]
	hostNamespace, hostName, found := strings.Cut(hostRef, "/")
	if !found {
		return nil, fmt.Errorf("invalid %s %q in secret %s/%s: %w", keyHostRef, hostRef, secret.Namespace, secret.Name, model.ErrInvalid)
	}
	host, err := listed[hostRef], error(nil)
	if host == nil {
		host, err = r.hosts.Get(ctx, hostNamespace, hostName)
	}
	if errors.Is(err, model.ErrNotFound) {
		err = model.ErrHostMissing
	}
	if err != nil {
		return nil, fmt.Errorf("resolving host %s for repository %s/%s: %w", hostRef, secret.Namespace, secret.Name, err)
	}

	url := resticURL(host, data[keyPath])
	credentials := maps.Clone(host.Credentials)
	if credentials == nil {
		credentials = map[string]string{}
	}
	credentials[keyResticRepository] = url
	credentials[keyResticPassword] = data[keyResticPassword]

	return &model.ResticRepository{
		Name:           secret.Name,
		Namespace:      secret.Namespace,
		Type:           model.InferBackendType(url),
		URL:            url,
		HostRef:        hostRef,
		Path:           data[keyPath],
		Credentials:    credentials,
		HostSecretName: hostName,
	}, nil
}

// resticURL joins the host's base URL and the repository path. An SFTP base URL that ends in ":" (a
// path relative to the login directory) takes the path without a slash.
func resticURL(host *model.Host, path string) string {
	baseURL := strings.TrimRight(host.BaseURL, "/")
	path = strings.TrimLeft(path, "/")
	switch {
	case path == "":
		return baseURL
	case host.Type == model.BackendTypeSFTP && strings.HasSuffix(baseURL, ":"):
		return baseURL + path
	default:
		return baseURL + "/" + path
	}
}

// setIfNotEmpty sets data[key] unless value is empty, so an update keeps what it does not name.
func setIfNotEmpty(data map[string][]byte, key, value string) {
	if value != "" {
		data[key] = []byte(value)
	}
}
