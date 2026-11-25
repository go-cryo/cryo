package repository

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strconv"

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

// NewBackupJobRepository builds the repository from options.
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
		job := toBackupJob(&configMaps.Items[index])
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
	return toBackupJob(configMap), nil
}

// Create writes the job's credential Secrets, then its ConfigMap.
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
	if err := r.storeCredentials(ctx, types.NamespacedName{Namespace: namespace, Name: input.Name}, config, input.Postgres, input.S3); err != nil {
		return nil, err
	}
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
	created, err := r.clientSet.CoreV1().ConfigMaps(namespace).Create(ctx, configMap, metav1.CreateOptions{})
	if err != nil {
		return nil, fmt.Errorf("creating backup job config map %s/%s: %w", namespace, input.Name, mapError(err))
	}
	return toBackupJob(created), nil
}

// Update changes the non-empty values of input, guarded by the read resourceVersion (DAT-008).
func (r *BackupJobRepository) Update(ctx context.Context, namespace, name string, input *model.UpdateBackupJobInput) (*model.BackupJob, error) {
	namespace = targetNamespace(namespace, r.namespace)
	configMap, err := r.clientSet.CoreV1().ConfigMaps(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("getting backup job config map %s/%s: %w", namespace, name, mapError(err))
	}
	config, err := parseBackupJobConfig(configMap.Data[backupJobDataKey])
	if err != nil {
		return nil, fmt.Errorf("parsing existing backup job config %s/%s: %w", namespace, name, err)
	}
	config.apply(input)
	if err := r.storeCredentials(ctx, types.NamespacedName{Namespace: namespace, Name: name}, config, input.Postgres, input.S3); err != nil {
		return nil, err
	}
	data, err := yaml.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("marshaling backup job config: %w", err)
	}
	if configMap.Data == nil {
		configMap.Data = map[string]string{}
	}
	configMap.Data[backupJobDataKey] = string(data)

	updated, err := r.clientSet.CoreV1().ConfigMaps(namespace).Update(ctx, configMap, metav1.UpdateOptions{})
	if err != nil {
		return nil, fmt.Errorf("updating backup job config map %s/%s: %w", namespace, name, mapError(err))
	}
	return toBackupJob(updated), nil
}

// Delete removes the job's ConfigMap. Its credential Secrets stay, as before.
func (r *BackupJobRepository) Delete(ctx context.Context, namespace, name string) error {
	namespace = targetNamespace(namespace, r.namespace)
	if err := r.clientSet.CoreV1().ConfigMaps(namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil {
		return fmt.Errorf("deleting backup job config map %s/%s: %w", namespace, name, mapError(err))
	}
	return nil
}

// storeCredentials writes the Secrets of the given credential blocks and puts the blocks, now pointing
// at those Secrets and without the plaintext values, into config. A nil block keeps config's block.
func (r *BackupJobRepository) storeCredentials(ctx context.Context, job types.NamespacedName, config *backupJobConfig, postgres *model.PostgresConfig, bucket *model.S3Config) error {
	if postgres != nil {
		stored, err := r.storePostgresCredentials(ctx, job, postgres)
		if err != nil {
			return err
		}
		config.Postgres = stored
	}
	if bucket != nil {
		stored, err := r.storeS3Credentials(ctx, job, bucket)
		if err != nil {
			return err
		}
		config.S3 = stored
	}
	return nil
}

// storePostgresCredentials writes <job>-psql-credentials and returns the config to store. Without a new
// password the stored one stays.
func (r *BackupJobRepository) storePostgresCredentials(ctx context.Context, job types.NamespacedName, postgres *model.PostgresConfig) (*model.PostgresConfig, error) {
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
	if err := r.writeCredentialSecret(ctx, secret, keepPassword); err != nil {
		return nil, fmt.Errorf("storing psql credential secret %s/%s: %w", secret.Namespace, secret.Name, err)
	}
	stored := *postgres
	stored.CredentialSecretRef = secret.Name
	stored.Password = ""
	return &stored, nil
}

// storeS3Credentials writes <job>-s3-credentials when the input carries keys and returns the config to
// store; without keys the config is stored as given.
func (r *BackupJobRepository) storeS3Credentials(ctx context.Context, job types.NamespacedName, bucket *model.S3Config) (*model.S3Config, error) {
	stored := *bucket
	if bucket.AccessKey == "" && bucket.SecretKey == "" {
		return &stored, nil
	}
	secret := newCredentialSecret(job, "-s3-credentials")
	secret.Data = map[string][]byte{
		"accessKey": []byte(bucket.AccessKey),
		"secretKey": []byte(bucket.SecretKey),
	}
	if err := r.writeCredentialSecret(ctx, secret, nil); err != nil {
		return nil, fmt.Errorf("storing s3 credential secret %s/%s: %w", secret.Namespace, secret.Name, err)
	}
	stored.CredentialsSecretRef = &model.S3CredentialRef{Name: secret.Name, AccessKeyKey: "accessKey", SecretKeyKey: "secretKey"}
	stored.AccessKey = ""
	stored.SecretKey = ""
	return &stored, nil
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
// of dropping out of them.
func toBackupJob(configMap *corev1.ConfigMap) *model.BackupJob {
	job := &model.BackupJob{
		Name:          configMap.Name,
		Namespace:     configMap.Namespace,
		CreatedAt:     configMap.CreationTimestamp.Time,
		ConfigVersion: configMap.ResourceVersion,
	}
	data := configMap.Data[backupJobDataKey]
	if data == "" {
		job.ConfigError = fmt.Sprintf("config map %s/%s misses the %q data key", configMap.Namespace, configMap.Name, backupJobDataKey)
		return job
	}
	config, err := parseBackupJobConfig(data)
	job.Type = config.Type
	job.Schedule = config.Schedule
	job.Suspend = config.Suspend
	job.RepositoryRef = config.RepositoryRef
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
		job.ConfigError = err.Error()
	}
	return job
}
