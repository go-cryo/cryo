package model

import (
	"errors"
	"fmt"
	"time"

	"github.com/robfig/cron/v3"
	"k8s.io/apimachinery/pkg/api/resource"
)

// BackupJobType is what a backup job backs up. The values are the wire and YAML format.
type BackupJobType string

const (
	BackupJobTypePostgres BackupJobType = "psql"
	BackupJobTypeS3       BackupJobType = "s3"
	BackupJobTypePVC      BackupJobType = "pvc"
)

// StagingVolume is where a psql or s3 worker writes its dump before restic reads it. The values are the
// wire and YAML format.
type StagingVolume string

const (
	// StagingVolumePVC is a PVC created for the run and deleted after it; the default.
	StagingVolumePVC StagingVolume = "pvc"
	// StagingVolumeEmptyDir is an emptyDir on the node with stagingSize as its sizeLimit: no
	// provisioner, gone with the pod, but it consumes the node's ephemeral storage.
	StagingVolumeEmptyDir StagingVolume = "emptyDir"
)

// ConfigErrorCode tells how a backup job's stored config is broken, and so how it can be fixed. The
// values are the wire format.
type ConfigErrorCode string

const (
	// ConfigErrorUnparsable is YAML that does not parse: only an edit of the ConfigMap fixes it.
	ConfigErrorUnparsable ConfigErrorCode = "unparsable"
	// ConfigErrorInvalid is a config that parses but breaks a rule: an update through the API can fix it.
	ConfigErrorInvalid ConfigErrorCode = "invalid"
)

// OrDefault is the volume, with absent meaning StagingVolumePVC.
func (v StagingVolume) OrDefault() StagingVolume {
	if v == "" {
		return StagingVolumePVC
	}
	return v
}

// BackupJob is a scheduled backup into a restic repository. LastRun and NextRun are filled by the
// reader, not stored.
type BackupJob struct {
	// ConfigError, when set, says why the stored config is invalid; such a job holds what of its config
	// parsed, is not scheduled and cannot be triggered until its config is fixed.
	ConfigError string `json:"configError,omitempty"`
	// ConfigErrorCode classifies ConfigError; set exactly when ConfigError is.
	ConfigErrorCode ConfigErrorCode `json:"configErrorCode,omitempty"`
	// ConfigVersion is the stored config's version (the ConfigMap's resourceVersion).
	ConfigVersion string           `json:"-"`
	Name          string           `json:"name"`
	Namespace     string           `json:"namespace"`
	Type          BackupJobType    `json:"type"`
	Schedule      string           `json:"schedule"`
	Suspend       bool             `json:"suspend"`
	RepositoryRef string           `json:"repositoryRef"`
	Image         string           `json:"image,omitempty"`
	Retention     *RetentionPolicy `json:"retention,omitempty"`
	// DeadlineSeconds overrides Settings.JobDeadlineSeconds for this job's worker; nil uses it.
	DeadlineSeconds *int64          `json:"deadlineSeconds,omitempty"`
	Postgres        *PostgresConfig `json:"psql,omitempty"`
	S3              *S3Config       `json:"s3,omitempty"`
	PVC             *PVCConfig      `json:"pvc,omitempty"`
	CreatedAt       time.Time       `json:"createdAt"`
	LastRun         *BackupRun      `json:"lastRun,omitempty"`
	NextRun         *time.Time      `json:"nextRun,omitempty"`
	// Warnings are problems of the job's config that do not stop it from running; filled by the reader.
	Warnings []BackupJobWarning `json:"warnings,omitempty"`
}

// BackupJobWarningSharedSnapshotGroup is the warning of a job that writes into the same restic snapshot
// group of the same repository as other jobs: each of their runs forgets the group's snapshots with its
// own retention, the other jobs' snapshots included.
const BackupJobWarningSharedSnapshotGroup = "shared_snapshot_group"

// BackupJobWarning is one problem of a job's config that does not stop it from running.
type BackupJobWarning struct {
	Code    string   `json:"code"`
	Message string   `json:"message"`
	Jobs    []string `json:"jobs,omitempty"` // the other backup jobs involved, namespace/name
}

// RetentionPolicy is restic's forget policy as a job stores it; an interval that is zero (or a policy
// that is nil) keeps DefaultRetention's value for it, see Effective.
type RetentionPolicy struct {
	KeepLast    int `json:"keepLast,omitempty" yaml:"keepLast,omitempty"`
	KeepDaily   int `json:"keepDaily,omitempty" yaml:"keepDaily,omitempty"`
	KeepWeekly  int `json:"keepWeekly,omitempty" yaml:"keepWeekly,omitempty"`
	KeepMonthly int `json:"keepMonthly,omitempty" yaml:"keepMonthly,omitempty"`
}

// DefaultRetention is the policy of every interval a job leaves unset: the defaults the worker scripts
// have always applied (hack/backup/restic-*.sh, ${KEEP_LAST:-1} and so on), so a job keeps the history it
// kept before the controller passed every interval.
var DefaultRetention = RetentionPolicy{KeepLast: 1, KeepDaily: 7, KeepWeekly: 4, KeepMonthly: 12}

// Effective is the policy the worker applies: every interval above zero as given, every other one from
// DefaultRetention. A nil policy is DefaultRetention.
func (p *RetentionPolicy) Effective() RetentionPolicy {
	effective := DefaultRetention
	if p == nil {
		return effective
	}
	for _, keep := range []struct {
		given     int
		effective *int
	}{
		{p.KeepLast, &effective.KeepLast},
		{p.KeepDaily, &effective.KeepDaily},
		{p.KeepWeekly, &effective.KeepWeekly},
		{p.KeepMonthly, &effective.KeepMonthly},
	} {
		if keep.given > 0 {
			*keep.effective = keep.given
		}
	}
	return effective
}

// PostgresConfig is the database a psql job dumps. Password is write-only: it goes into the job's
// credential Secret and never into the stored config.
type PostgresConfig struct {
	Hostname                string        `json:"hostname" yaml:"hostname"`
	Port                    int           `json:"port,omitempty" yaml:"port,omitempty"`
	Username                string        `json:"username" yaml:"username"`
	Database                string        `json:"database" yaml:"database"`
	Password                string        `json:"password,omitempty" yaml:"-"`
	CredentialSecretRef     string        `json:"credentialSecretRef,omitempty" yaml:"credentialSecretRef,omitempty"`
	StagingVolume           StagingVolume `json:"stagingVolume,omitempty" yaml:"stagingVolume,omitempty"`
	StagingSize             string        `json:"stagingSize,omitempty" yaml:"stagingSize,omitempty"`
	StagingStorageClassName string        `json:"stagingStorageClassName,omitempty" yaml:"stagingStorageClassName,omitempty"`
}

// S3Config is the bucket an s3 job copies. AccessKey and SecretKey are write-only like
// PostgresConfig.Password.
type S3Config struct {
	Endpoint                string           `json:"endpoint" yaml:"endpoint"`
	Bucket                  string           `json:"bucket" yaml:"bucket"`
	CredentialsSecretRef    *S3CredentialRef `json:"credentialsSecretRef,omitempty" yaml:"credentialsSecretRef,omitempty"`
	AccessKey               string           `json:"accessKey,omitempty" yaml:"-"`
	SecretKey               string           `json:"secretKey,omitempty" yaml:"-"`
	StagingVolume           StagingVolume    `json:"stagingVolume,omitempty" yaml:"stagingVolume,omitempty"`
	StagingSize             string           `json:"stagingSize,omitempty" yaml:"stagingSize,omitempty"`
	StagingStorageClassName string           `json:"stagingStorageClassName,omitempty" yaml:"stagingStorageClassName,omitempty"`
}

// PVCConfig is the claim a pvc job snapshots and backs up.
type PVCConfig struct {
	ClaimName               string `json:"claimName" yaml:"claimName"`
	VolumeSnapshotClassName string `json:"volumeSnapshotClassName,omitempty" yaml:"volumeSnapshotClassName,omitempty"`
	SnapshotRetention       int    `json:"snapshotRetention,omitempty" yaml:"snapshotRetention,omitempty"`
	StagingStorageClassName string `json:"stagingStorageClassName,omitempty" yaml:"stagingStorageClassName,omitempty"`
	// StagingAccessMode is the access mode of the staging PVC restored from the
	// snapshot (default ReadWriteOnce). ReadOnlyMany lets CSI drivers that support
	// it mount the snapshot directly instead of cloning it, e.g. ceph-csi CephFS
	// with a backingSnapshot: "true" StorageClass.
	StagingAccessMode string `json:"stagingAccessMode,omitempty" yaml:"stagingAccessMode,omitempty"`
}

// S3CredentialRef names the Secret and its keys that hold the bucket credentials.
type S3CredentialRef struct {
	Name         string `json:"name" yaml:"name"`
	AccessKeyKey string `json:"accessKeyKey" yaml:"accessKeyKey"`
	SecretKeyKey string `json:"secretKeyKey" yaml:"secretKeyKey"`
}

// CreateBackupJobInput describes a new backup job; the config block matches Type.
type CreateBackupJobInput struct {
	Name            string           `json:"name"`
	Namespace       string           `json:"namespace"`
	Type            BackupJobType    `json:"type"`
	Schedule        string           `json:"schedule"`
	Suspend         bool             `json:"suspend"`
	RepositoryRef   string           `json:"repositoryRef"`
	Image           string           `json:"image,omitempty"`
	Retention       *RetentionPolicy `json:"retention,omitempty"`
	DeadlineSeconds *int64           `json:"deadlineSeconds,omitempty"`
	Postgres        *PostgresConfig  `json:"psql,omitempty"`
	S3              *S3Config        `json:"s3,omitempty"`
	PVC             *PVCConfig       `json:"pvc,omitempty"`
}

// UpdateBackupJobInput changes a backup job; empty and nil values keep the current ones, the Clear flags
// remove an override so the default applies again.
type UpdateBackupJobInput struct {
	// Type repairs a job whose stored type is missing or unknown; it never changes a valid one.
	Type            BackupJobType    `json:"type,omitempty"`
	Schedule        string           `json:"schedule,omitempty"`
	Suspend         *bool            `json:"suspend,omitempty"`
	RepositoryRef   string           `json:"repositoryRef,omitempty"`
	Image           string           `json:"image,omitempty"`
	Retention       *RetentionPolicy `json:"retention,omitempty"`
	DeadlineSeconds *int64           `json:"deadlineSeconds,omitempty"`
	Postgres        *PostgresConfig  `json:"psql,omitempty"`
	S3              *S3Config        `json:"s3,omitempty"`
	PVC             *PVCConfig       `json:"pvc,omitempty"`
	// ClearImage, ClearRetention and ClearDeadlineSeconds remove the job's image, retention and
	// deadline overrides; each excludes a value for its field.
	ClearImage           bool `json:"clearImage,omitempty"`
	ClearRetention       bool `json:"clearRetention,omitempty"`
	ClearDeadlineSeconds bool `json:"clearDeadlineSeconds,omitempty"`
}

// clearConflictReason refuses a clear flag sent together with a value for its field.
const clearConflictReason = "cannot be combined with a value for the same field"

// ValidateClears refuses a field given a value and cleared at once; every problem is a *FieldError.
func (i *UpdateBackupJobInput) ValidateClears() error {
	var problems []error
	for _, flag := range []struct {
		field   string
		cleared bool
		given   bool
	}{
		{"clearImage", i.ClearImage, i.Image != ""},
		{"clearRetention", i.ClearRetention, i.Retention != nil},
		{"clearDeadlineSeconds", i.ClearDeadlineSeconds, i.DeadlineSeconds != nil},
	} {
		if flag.cleared && flag.given {
			problems = append(problems, &FieldError{Field: flag.field, Reason: clearConflictReason})
		}
	}
	return errors.Join(problems...)
}

// Validate checks the rules of the job's fields that the YAML structure cannot express: the deadline
// and the staging settings of the psql and s3 blocks. Every problem is a *FieldError.
func (j *BackupJob) Validate() error {
	problems := []error{validateDeadlineSeconds("deadlineSeconds", j.DeadlineSeconds)}
	if j.Postgres != nil {
		problems = append(problems, validateStaging("psql", j.Postgres.StagingVolume, j.Postgres.StagingSize, j.Postgres.StagingStorageClassName)...)
	}
	if j.S3 != nil {
		problems = append(problems, validateStaging("s3", j.S3.StagingVolume, j.S3.StagingSize, j.S3.StagingStorageClassName)...)
	}
	return errors.Join(problems...)
}

// ValidateSchedule is a *FieldError on schedule unless the scheduler can parse the cron expression.
func ValidateSchedule(schedule string) error {
	if schedule == "" {
		return &FieldError{Field: "schedule", Reason: "is required"}
	}
	if _, err := cron.ParseStandard(schedule); err != nil {
		return &FieldError{Field: "schedule", Reason: "must be a valid cron expression such as 0 3 * * *"}
	}
	return nil
}

// validateStaging checks one block's staging settings; block is its JSON and YAML key.
func validateStaging(block string, volume StagingVolume, size, storageClassName string) []error {
	var problems []error
	switch volume {
	case "", StagingVolumePVC:
	case StagingVolumeEmptyDir:
		if storageClassName != "" {
			// Silently ignoring it would hide a config that does not do what its author thinks.
			problems = append(problems, &FieldError{Field: block + ".stagingStorageClassName", Reason: "applies to pvc staging only"})
		}
	default:
		problems = append(problems, &FieldError{
			Field:  block + ".stagingVolume",
			Reason: fmt.Sprintf("%q is not one of %s, %s", volume, StagingVolumePVC, StagingVolumeEmptyDir),
		})
	}
	if size != "" {
		if _, err := resource.ParseQuantity(size); err != nil {
			problems = append(problems, &FieldError{Field: block + ".stagingSize", Reason: fmt.Sprintf("%q is not a Kubernetes quantity such as 20Gi", size)})
		}
	}
	return problems
}
