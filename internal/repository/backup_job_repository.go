package repository

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"

	cryokubernetes "github.com/go-cryo/cryo/internal/kubernetes"
	"github.com/go-cryo/cryo/internal/model"
	wideevent "github.com/govengers/wide-event-logger"
	"gopkg.in/yaml.v3"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

const (
	backupJobSelector = cryokubernetes.LabelBackupJobConfig + "=true"
	backupJobDataKey  = "config"
)

// BackupJobRepositoryOptions configures a BackupJobRepository.
type BackupJobRepositoryOptions struct {
	ClientSet kubernetes.Interface // required
	Namespace string               // the watched namespace; empty lists every namespace
}

// BackupJobRepository stores backup jobs as labeled ConfigMaps with the YAML config under "config". The
// database password and the bucket keys of a job go into their own Secrets, never into the ConfigMap.
type BackupJobRepository struct {
	clientSet kubernetes.Interface
	namespace string
}

func NewBackupJobRepository(options *BackupJobRepositoryOptions) (*BackupJobRepository, error) {
	if options == nil || options.ClientSet == nil {
		return nil, errors.New("backup job repository: ClientSet is required")
	}
	return &BackupJobRepository{clientSet: options.ClientSet, namespace: options.Namespace}, nil
}

// List returns every backup job of the watched namespace, the ones with an invalid config too (their
// ConfigError says why); how many are invalid is recorded on the wide event.
func (r *BackupJobRepository) List(ctx context.Context) ([]*model.BackupJob, error) {
	configMaps, err := r.clientSet.CoreV1().ConfigMaps(r.namespace).List(ctx, metav1.ListOptions{LabelSelector: backupJobSelector})
	if err != nil {
		return nil, fmt.Errorf("listing backup job config maps: %w", mapError(err))
	}
	jobs := make([]*model.BackupJob, 0, len(configMaps.Items))
	invalid, firstError := 0, ""
	for index := range configMaps.Items {
		job := toBackupJob(&configMaps.Items[index], r.namespace)
		if job.ConfigError != "" {
			invalid++
			firstError = cmp.Or(firstError, job.ConfigError)
		}
		jobs = append(jobs, job)
	}
	if invalid > 0 {
		wideevent.FromContext(ctx).Int("kubernetes.invalid.backup_jobs", invalid).String("kubernetes.invalid.backup_jobs_error", firstError)
	}
	return jobs, nil
}

// Get returns one backup job; one with an invalid config carries its ConfigError.
func (r *BackupJobRepository) Get(ctx context.Context, namespace, name string) (*model.BackupJob, error) {
	namespace = targetNamespace(namespace, r.namespace)
	configMap, err := r.clientSet.CoreV1().ConfigMaps(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("getting backup job config map %s/%s: %w", namespace, name, mapError(err))
	}
	return toBackupJob(configMap, r.namespace), nil
}

// Create writes the job's ConfigMap, then its credential Secrets: a name that is taken answers its
// conflict before any Secret is touched, so a refused create never changes the credentials of the job
// that holds the name. A failed Secret write removes the new ConfigMap again, that one only.
func (r *BackupJobRepository) Create(ctx context.Context, input *model.CreateBackupJobInput) (*model.BackupJob, error) {
	namespace := targetNamespace(input.Namespace, r.namespace)
	config := &backupJobConfig{
		Type:            input.Type,
		Schedule:        input.Schedule,
		Suspend:         input.Suspend,
		RepositoryRef:   input.RepositoryRef,
		Image:           input.Image,
		Retention:       input.Retention,
		DeadlineSeconds: input.DeadlineSeconds,
		PVC:             input.PVC,
	}
	secrets := credentialBlocks(types.NamespacedName{Namespace: namespace, Name: input.Name}, config, input.Postgres, input.S3)
	data, err := yaml.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("marshaling backup job config: %w", err)
	}
	configMap := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      input.Name,
			Namespace: namespace,
			Labels:    map[string]string{cryokubernetes.LabelBackupJobConfig: "true"},
		},
		Data: map[string]string{backupJobDataKey: string(data)},
	}
	configMaps := r.clientSet.CoreV1().ConfigMaps(namespace)
	created, err := configMaps.Create(ctx, configMap, metav1.CreateOptions{})
	if err != nil {
		return nil, fmt.Errorf("creating backup job config map %s/%s: %w", namespace, input.Name, mapError(err))
	}
	if err := r.writeCredentialSecrets(ctx, secrets); err != nil {
		// The UID keeps the rollback off a job of the same name that replaced this one meanwhile.
		rollback := metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &created.UID}}
		if deleteError := configMaps.Delete(ctx, input.Name, rollback); deleteError != nil {
			wideevent.FromContext(ctx).Err("kubernetes.rollback_error", deleteError)
		}
		return nil, err
	}
	return toBackupJob(created, r.namespace), nil
}

// Update changes the non-empty values of input, guarded by the read resourceVersion (DAT-008). A stored
// config that misses a required field is repaired by an input that supplies it: the merged config is
// validated, not the stored one; a type is accepted only while the stored one is missing or unknown.
// Stored YAML that does not parse is a model.ErrConflict: only an edit of the ConfigMap fixes it. The
// ConfigMap is written before the credential Secrets, so an update refused for a conflict leaves the
// Secrets as they were; a failed Secret write restores the previous ConfigMap data.
func (r *BackupJobRepository) Update(ctx context.Context, namespace, name string, input *model.UpdateBackupJobInput) (*model.BackupJob, error) {
	namespace = targetNamespace(namespace, r.namespace)
	configMap, err := r.clientSet.CoreV1().ConfigMaps(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("getting backup job config map %s/%s: %w", namespace, name, mapError(err))
	}
	config, err := unmarshalBackupJobConfig(configMap.Data[backupJobDataKey])
	if err != nil {
		return nil, fmt.Errorf("backup job %s/%s: its ConfigMap must be fixed directly: %w: %w", namespace, name, model.ErrConflict, err)
	}
	if input.Type != "" && input.Type != config.Type && config.knownType() {
		return nil, &model.FieldError{Field: "type", Reason: "cannot be changed"}
	}
	config.apply(input)
	secrets := credentialBlocks(types.NamespacedName{Namespace: namespace, Name: name}, config, input.Postgres, input.S3)
	if err := config.validated(); err != nil { // after the blocks are in: an input may supply a missing one
		return nil, err
	}
	data, err := yaml.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("marshaling backup job config: %w", err)
	}
	previous := maps.Clone(configMap.Data)
	if configMap.Data == nil {
		configMap.Data = map[string]string{}
	}
	configMap.Data[backupJobDataKey] = string(data)

	configMaps := r.clientSet.CoreV1().ConfigMaps(namespace)
	updated, err := configMaps.Update(ctx, configMap, metav1.UpdateOptions{})
	if err != nil {
		return nil, fmt.Errorf("updating backup job config map %s/%s: %w", namespace, name, mapError(err))
	}
	if err := r.writeCredentialSecrets(ctx, secrets); err != nil {
		// The written resourceVersion keeps the restore off a config that changed meanwhile.
		restored := updated.DeepCopy()
		restored.Data = previous
		if _, restoreError := configMaps.Update(ctx, restored, metav1.UpdateOptions{}); restoreError != nil {
			wideevent.FromContext(ctx).Err("kubernetes.rollback_error", restoreError)
		}
		return nil, err
	}
	return toBackupJob(updated, r.namespace), nil
}

// Delete removes the job's ConfigMap. Its credential Secrets stay.
func (r *BackupJobRepository) Delete(ctx context.Context, namespace, name string) error {
	namespace = targetNamespace(namespace, r.namespace)
	if err := r.clientSet.CoreV1().ConfigMaps(namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil {
		return fmt.Errorf("deleting backup job config map %s/%s: %w", namespace, name, mapError(err))
	}
	return nil
}

// credentialSecret is a credential Secret to write; merge, if set, sees the existing Secret first.
type credentialSecret struct {
	secret *corev1.Secret
	merge  func(existing *corev1.Secret)
	block  string // the config block it holds the credentials of
}

// credentialBlocks puts the given credential blocks into config, pointing at the job's credential Secrets
// and without the plaintext values, and answers the Secrets that hold those values. A nil block keeps
// config's block.
func credentialBlocks(job types.NamespacedName, config *backupJobConfig, postgres *model.PostgresConfig, bucket *model.S3Config) []credentialSecret {
	var secrets []credentialSecret
	if postgres != nil {
		stored, secret := postgresCredentials(job, postgres)
		config.Postgres = stored
		secrets = append(secrets, secret)
	}
	if bucket != nil {
		stored, secret := s3Credentials(job, bucket)
		config.S3 = stored
		if secret != nil {
			secrets = append(secrets, *secret)
		}
	}
	return secrets
}

// postgresCredentials is the psql block to store and its Secret <job>-psql-credentials. Without a new
// password the stored one stays.
func postgresCredentials(job types.NamespacedName, postgres *model.PostgresConfig) (*model.PostgresConfig, credentialSecret) {
	secret := newCredentialSecret(job, "-psql-credentials")
	secret.Data = map[string][]byte{
		"hostname": []byte(postgres.Hostname),
		"username": []byte(postgres.Username),
		"database": []byte(postgres.Database),
	}
	if postgres.Port > 0 {
		secret.Data["port"] = []byte(strconv.Itoa(postgres.Port))
	}
	setIfNotEmpty(secret.Data, "password", postgres.Password)
	keepPassword := func(existing *corev1.Secret) {
		if password, found := existing.Data["password"]; found && postgres.Password == "" {
			secret.Data["password"] = password
		}
	}
	stored := *postgres
	stored.CredentialSecretRef = secret.Name
	stored.Password = ""
	return &stored, credentialSecret{secret: secret, merge: keepPassword, block: "psql"}
}

// s3Credentials is the s3 block to store and, when the input carries keys, its Secret
// <job>-s3-credentials; without keys the block is stored as given.
func s3Credentials(job types.NamespacedName, bucket *model.S3Config) (*model.S3Config, *credentialSecret) {
	stored := *bucket
	if bucket.AccessKey == "" && bucket.SecretKey == "" {
		return &stored, nil
	}
	secret := newCredentialSecret(job, "-s3-credentials")
	secret.Data = map[string][]byte{
		"accessKey": []byte(bucket.AccessKey),
		"secretKey": []byte(bucket.SecretKey),
	}
	stored.CredentialsSecretRef = &model.S3CredentialRef{Name: secret.Name, AccessKeyKey: "accessKey", SecretKeyKey: "secretKey"}
	stored.AccessKey = ""
	stored.SecretKey = ""
	return &stored, &credentialSecret{secret: secret, block: "s3"}
}

// newCredentialSecret is the credential Secret <job><suffix>, labeled as cryo's and the job's.
func newCredentialSecret(job types.NamespacedName, suffix string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      job.Name + suffix,
			Namespace: job.Namespace,
			Labels:    map[string]string{cryokubernetes.LabelManagedBy: "cryo", cryokubernetes.LabelBackupJob: job.Name},
		},
		Type: corev1.SecretTypeOpaque,
	}
}

// writeCredentialSecrets writes every Secret in turn and answers the first failure.
func (r *BackupJobRepository) writeCredentialSecrets(ctx context.Context, secrets []credentialSecret) error {
	for _, credentials := range secrets {
		if err := r.writeCredentialSecret(ctx, credentials.secret, credentials.merge); err != nil {
			return fmt.Errorf("storing %s credential secret %s/%s: %w", credentials.block, credentials.secret.Namespace, credentials.secret.Name, err)
		}
	}
	return nil
}

// writeCredentialSecret replaces the data of the existing Secret with the data of secret, or creates
// secret. merge, if set, sees the existing Secret first.
func (r *BackupJobRepository) writeCredentialSecret(ctx context.Context, secret *corev1.Secret, merge func(existing *corev1.Secret)) error {
	secrets := r.clientSet.CoreV1().Secrets(secret.Namespace)
	existing, err := secrets.Get(ctx, secret.Name, metav1.GetOptions{})
	switch {
	case err == nil:
		if merge != nil {
			merge(existing)
		}
		existing.Data = secret.Data
		_, err = secrets.Update(ctx, existing, metav1.UpdateOptions{})
	case apierrors.IsNotFound(err):
		_, err = secrets.Create(ctx, secret, metav1.CreateOptions{})
	}
	return mapError(err)
}

// toBackupJob reads the job from its ConfigMap. A config that does not parse or validate gives the job
// what parsed and the reason as its ConfigError: the job stays visible to the API and the alerts instead
// of dropping out of them. A repositoryRef without a namespace gets the one it resolves in (watched, else
// the fallback): "/archive" and "ops/archive" name one repository, and the ref is its identity.
func toBackupJob(configMap *corev1.ConfigMap, watched string) *model.BackupJob {
	job := &model.BackupJob{
		Name:          configMap.Name,
		Namespace:     configMap.Namespace,
		CreatedAt:     configMap.CreationTimestamp.Time,
		ConfigVersion: configMap.ResourceVersion,
	}
	data := configMap.Data[backupJobDataKey]
	if data == "" {
		job.ConfigError = fmt.Sprintf("config map %s/%s misses the %q data key", configMap.Namespace, configMap.Name, backupJobDataKey)
		job.ConfigErrorCode = model.ConfigErrorInvalid
		return job
	}
	config, err := unmarshalBackupJobConfig(data)
	if err != nil {
		job.ConfigError, job.ConfigErrorCode = err.Error(), model.ConfigErrorUnparsable
		return job
	}
	err = config.validated()
	job.Type = config.Type
	job.Schedule = config.Schedule
	job.Suspend = config.Suspend
	job.RepositoryRef = config.RepositoryRef
	if name, found := strings.CutPrefix(config.RepositoryRef, "/"); found {
		job.RepositoryRef = targetNamespace("", watched) + "/" + name
	}
	job.Image = config.Image
	job.Retention = config.Retention
	job.DeadlineSeconds = config.DeadlineSeconds
	job.Postgres = config.Postgres
	job.S3 = config.S3
	job.PVC = config.PVC
	if err == nil {
		err = job.Validate()
	}
	if err != nil {
		job.ConfigError, job.ConfigErrorCode = err.Error(), model.ConfigErrorInvalid
	}
	return job
}
