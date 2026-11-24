package model

import "time"

// BackupJobType is what a backup job backs up. The values are the wire and YAML format.
type BackupJobType string

const (
	BackupJobTypePostgres BackupJobType = "psql"
	BackupJobTypeS3       BackupJobType = "s3"
	BackupJobTypePVC      BackupJobType = "pvc"
)

// BackupJob is a scheduled backup into a restic repository. LastRun and NextRun are filled by the
// reader, not stored.
type BackupJob struct {
	Name          string           `json:"name"`
	Namespace     string           `json:"namespace"`
	Type          BackupJobType    `json:"type"`
	Schedule      string           `json:"schedule"`
	Suspend       bool             `json:"suspend"`
	RepositoryRef string           `json:"repositoryRef"`
	Image         string           `json:"image,omitempty"`
	Retention     *RetentionPolicy `json:"retention,omitempty"`
	Postgres      *PostgresConfig  `json:"psql,omitempty"`
	S3            *S3Config        `json:"s3,omitempty"`
	PVC           *PVCConfig       `json:"pvc,omitempty"`
	CreatedAt     time.Time        `json:"createdAt"`
	LastRun       *BackupRun       `json:"lastRun,omitempty"`
	NextRun       *time.Time       `json:"nextRun,omitempty"`
}

// RetentionPolicy is restic's forget policy; zero keeps that interval unbounded.
type RetentionPolicy struct {
	KeepLast    int `json:"keepLast,omitempty" yaml:"keepLast,omitempty"`
	KeepDaily   int `json:"keepDaily,omitempty" yaml:"keepDaily,omitempty"`
	KeepWeekly  int `json:"keepWeekly,omitempty" yaml:"keepWeekly,omitempty"`
	KeepMonthly int `json:"keepMonthly,omitempty" yaml:"keepMonthly,omitempty"`
}

// PostgresConfig is the database a psql job dumps. Password is write-only: it goes into the job's
// credential Secret and never into the stored config.
type PostgresConfig struct {
	Hostname                string `json:"hostname" yaml:"hostname"`
	Port                    int    `json:"port,omitempty" yaml:"port,omitempty"`
	Username                string `json:"username" yaml:"username"`
	Database                string `json:"database" yaml:"database"`
	Password                string `json:"password,omitempty" yaml:"-"`
	CredentialSecretRef     string `json:"credentialSecretRef,omitempty" yaml:"credentialSecretRef,omitempty"`
	StagingSize             string `json:"stagingSize,omitempty" yaml:"stagingSize,omitempty"`
	StagingStorageClassName string `json:"stagingStorageClassName,omitempty" yaml:"stagingStorageClassName,omitempty"`
}

// S3Config is the bucket an s3 job copies. AccessKey and SecretKey are write-only like
// PostgresConfig.Password.
type S3Config struct {
	Endpoint                string           `json:"endpoint" yaml:"endpoint"`
	Bucket                  string           `json:"bucket" yaml:"bucket"`
	CredentialsSecretRef    *S3CredentialRef `json:"credentialsSecretRef,omitempty" yaml:"credentialsSecretRef,omitempty"`
	AccessKey               string           `json:"accessKey,omitempty" yaml:"-"`
	SecretKey               string           `json:"secretKey,omitempty" yaml:"-"`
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
	Name          string           `json:"name"`
	Namespace     string           `json:"namespace"`
	Type          BackupJobType    `json:"type"`
	Schedule      string           `json:"schedule"`
	Suspend       bool             `json:"suspend"`
	RepositoryRef string           `json:"repositoryRef"`
	Image         string           `json:"image,omitempty"`
	Retention     *RetentionPolicy `json:"retention,omitempty"`
	Postgres      *PostgresConfig  `json:"psql,omitempty"`
	S3            *S3Config        `json:"s3,omitempty"`
	PVC           *PVCConfig       `json:"pvc,omitempty"`
}

// UpdateBackupJobInput changes a backup job; empty and nil values keep the current ones.
type UpdateBackupJobInput struct {
	Schedule      string           `json:"schedule,omitempty"`
	Suspend       *bool            `json:"suspend,omitempty"`
	RepositoryRef string           `json:"repositoryRef,omitempty"`
	Image         string           `json:"image,omitempty"`
	Retention     *RetentionPolicy `json:"retention,omitempty"`
	Postgres      *PostgresConfig  `json:"psql,omitempty"`
	S3            *S3Config        `json:"s3,omitempty"`
	PVC           *PVCConfig       `json:"pvc,omitempty"`
}
