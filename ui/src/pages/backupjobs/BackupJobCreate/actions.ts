// What the create page can do, for the agent (D24, D48): the name equals the livewire call name.
import type { AgentAction } from '@/ui/agent/types'

export const createBackupJob: AgentAction = {
  name: 'createBackupJob',
  description: 'Adds a backup job and opens it. Give name, type, schedule, repositoryRef and the block of the type (psql, s3 or pvc).',
  params: {
    name: 'Kubernetes name of the job',
    namespace: "Namespace; empty is the controller's",
    type: 'psql, s3 or pvc',
    schedule: 'Cron expression, e.g. 0 2 * * *',
    repositoryRef: 'namespace/name of the restic repository',
    psql: '{ hostname, port, username, database, password, stagingVolume, stagingSize, stagingStorageClassName }',
    s3: '{ endpoint, bucket, accessKey, secretKey or credentialsSecretRef { name, accessKeyKey, secretKeyKey }, stagingVolume, stagingSize, stagingStorageClassName }',
    pvc: '{ claimName, volumeSnapshotClassName, snapshotRetention, stagingStorageClassName, stagingAccessMode }',
    retention: '{ keepLast, keepDaily, keepWeekly, keepMonthly }',
    deadlineSeconds: 'Seconds a run may take',
  },
  page: 'backupjobs.create',
  mutating: true,
}

export const actions: AgentAction[] = [createBackupJob]
