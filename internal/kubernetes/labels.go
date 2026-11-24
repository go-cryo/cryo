package kubernetes

// The labels cryo finds its objects by. They are the storage format: operators set them through GitOps
// and existing objects carry them, so they never change.
const (
	LabelRepositoryHost     = "go-cryo.github.com/repository-host" // host Secrets, "true"
	LabelRepository         = "go-cryo.github.com/repository"      // repository Secrets, "true"
	LabelBackupJobConfig    = "go-cryo.github.com/config"          // backup job ConfigMaps, "true"
	LabelSettings           = "go-cryo.github.com/settings"        // the settings ConfigMap, "true"
	LabelBackupJob          = "go-cryo.github.com/backup-job"      // worker Jobs, snapshots, credential Secrets: the job name
	LabelBackupJobNamespace = "go-cryo.github.com/backup-job-namespace"
	LabelManagedBy          = "go-cryo.github.com/managed-by"        // credential Secrets cryo wrote, "cryo"
	LabelStaging            = "go-cryo.github.com/staging"           // staging PVCs, "true"
	LabelAuthUser           = "go-cryo.github.com/auth-user"         // password login users, one Secret each, "true"
	LabelAuthSessionKeys    = "go-cryo.github.com/auth-session-keys" // the session encryption key Secret, "true"
)

// AnnotationRunError holds a failed run's error on its worker Job, log tail included, so the run
// history shows why it failed after the pods are gone.
const AnnotationRunError = "go-cryo.github.com/run-error"
