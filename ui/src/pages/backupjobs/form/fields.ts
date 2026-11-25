// The form shape of a backup job, shared by the create and the edit page. Number inputs hold null
// while empty; the wire accepts null for every number here (Go decodes it as "not given"), so the
// edit page sends these objects as its PUT body as they are. A psql, s3 or pvc block replaces the
// stored one as a whole on update, which is why the edit form always carries the full block.
import { calls, type UpdateBackupJobParameters } from '@/api/api'
import type { MutationTarget } from '@/api/runtime'
import type { BackupJobItem, BackupJobType, CreateBackupJobPayload, Retention, StagingVolume } from '@/api/types'
import { knownType } from '../backupjobs'

export interface RetentionFields { keepLast: number | null; keepDaily: number | null; keepWeekly: number | null; keepMonthly: number | null }

export interface PostgresFields {
  hostname: string
  port: number | null
  username: string
  database: string
  /** Write-only: empty keeps the stored password on update. */
  password: string
  stagingVolume: StagingVolume
  stagingSize: string
  stagingStorageClassName: string
}

export interface S3Fields {
  endpoint: string
  bucket: string
  /** Absent until the job names a Secret; a half-filled reference is refused by the server. */
  credentialsSecretRef?: { name: string; accessKeyKey: string; secretKeyKey: string } | undefined
  /** Write-only: given keys are stored in the Secret <job>-s3-credentials, which then becomes the reference. */
  accessKey: string
  secretKey: string
  stagingVolume: StagingVolume
  stagingSize: string
  stagingStorageClassName: string
}

export interface PVCFields {
  claimName: string
  volumeSnapshotClassName: string
  snapshotRetention: number | null
  stagingStorageClassName: string
  stagingAccessMode: string
}

/** The editable fields of a job: the body of updateBackupJob, the common part of createBackupJob. */
export interface JobFields {
  /** Edit: the stored type, sent only to repair a config that names none or an unknown one (the server refuses a change). */
  type?: BackupJobType | undefined
  schedule: string
  suspend: boolean
  repositoryRef: string
  image: string
  deadlineSeconds: number | null
  retention: RetentionFields
  psql?: PostgresFields | undefined
  s3?: S3Fields | undefined
  pvc?: PVCFields | undefined
  /** Edit only: Save removes the override, so the default applies again (clearOverride). */
  clearImage?: boolean | undefined
  clearRetention?: boolean | undefined
  clearDeadlineSeconds?: boolean | undefined
}

/** The fields an edit can remove, with the update body's flag that removes each. */
export const overrideFlags = { image: 'clearImage', retention: 'clearRetention', deadlineSeconds: 'clearDeadlineSeconds' } as const
export type Override = keyof typeof overrideFlags

/** The create page's form: the job's identity and type, and every type's block so a type switch keeps what was typed. */
export interface JobDraft extends JobFields {
  name: string
  namespace: string
  type: BackupJobType
  psql: PostgresFields
  s3: S3Fields
  pvc: PVCFields
  /** How the s3 block gets its credentials; not sent. */
  s3Credentials: S3Credentials
}

export type S3Credentials = 'secret' | 'keys'

/** updateBackupJob typed with the form's body: null numbers are what the generated payload calls absent. */
export const updateCall = calls.updateBackupJob as unknown as MutationTarget<UpdateBackupJobParameters, JobFields, BackupJobItem>

export const retentionFields = (retention: Retention | undefined): RetentionFields => ({
  keepLast: retention?.keepLast ?? null,
  keepDaily: retention?.keepDaily ?? null,
  keepWeekly: retention?.keepWeekly ?? null,
  keepMonthly: retention?.keepMonthly ?? null,
})

/** Every type's block, empty: the create draft's, and the edit form's for a block the stored config misses. */
const emptyBlocks = (): Pick<JobDraft, 'psql' | 's3' | 'pvc'> => ({
  psql: { hostname: '', port: 5432, username: '', database: '', password: '', stagingVolume: 'pvc', stagingSize: '', stagingStorageClassName: '' },
  s3: { endpoint: '', bucket: '', accessKey: '', secretKey: '', stagingVolume: 'pvc', stagingSize: '', stagingStorageClassName: '' },
  pvc: { claimName: '', volumeSnapshotClassName: '', snapshotRetention: null, stagingStorageClassName: '', stagingAccessMode: '' },
})

export function emptyDraft(): JobDraft {
  return {
    name: '', namespace: '', type: 'psql', schedule: '', suspend: false, repositoryRef: '', image: '', deadlineSeconds: null,
    retention: retentionFields(undefined),
    ...emptyBlocks(),
    s3Credentials: 'keys',
  }
}

/**
 * The edit form's fields from the stored job: the common fields and the block of its type. An invalid
 * config that misses its block gets an empty one to fill in; one without a known type gets every
 * type's, for the type the operator picks. An untouched empty block is not sent.
 */
export function jobFields(job: BackupJobItem): JobFields {
  const fields: JobFields = {
    type: job.type,
    schedule: job.schedule,
    suspend: job.suspend,
    repositoryRef: job.repositoryRef,
    image: job.image ?? '',
    deadlineSeconds: job.deadlineSeconds ?? null,
    retention: retentionFields(job.retention),
    clearImage: false,
    clearRetention: false,
    clearDeadlineSeconds: false,
  }
  if (job.psql) {
    const { hostname, port, username, database, stagingVolume, stagingSize, stagingStorageClassName } = job.psql
    fields.psql = { hostname, port: port ?? null, username, database, password: '', stagingVolume: stagingVolume ?? 'pvc', stagingSize: stagingSize ?? '', stagingStorageClassName: stagingStorageClassName ?? '' }
  }
  if (job.s3) {
    const { endpoint, bucket, credentialsSecretRef, stagingVolume, stagingSize, stagingStorageClassName } = job.s3
    fields.s3 = { endpoint, bucket, credentialsSecretRef, accessKey: '', secretKey: '', stagingVolume: stagingVolume ?? 'pvc', stagingSize: stagingSize ?? '', stagingStorageClassName: stagingStorageClassName ?? '' }
    if (credentialsSecretRef === undefined) delete fields.s3.credentialsSecretRef
  }
  if (job.pvc) {
    const { claimName, volumeSnapshotClassName, snapshotRetention, stagingStorageClassName, stagingAccessMode } = job.pvc
    fields.pvc = {
      claimName,
      volumeSnapshotClassName: volumeSnapshotClassName ?? '',
      snapshotRetention: snapshotRetention ?? null,
      stagingStorageClassName: stagingStorageClassName ?? '',
      stagingAccessMode: stagingAccessMode ?? '',
    }
  }
  const empty = emptyBlocks()
  const misses = (type: BackupJobType): boolean => fields[type] === undefined && (job.type === type || !knownType(job.type))
  if (misses('psql')) fields.psql = empty.psql
  if (misses('s3')) fields.s3 = empty.s3
  if (misses('pvc')) fields.pvc = empty.pvc
  return fields
}

/**
 * Switches how the s3 block gets its credentials. Naming a Secret drops the typed keys: the server
 * stores given keys in <job>-s3-credentials and points the job there instead of the named Secret. The
 * reference starts empty so its three fields can bind.
 */
export function chooseS3Credentials(bucket: S3Fields, choice: S3Credentials): void {
  if (choice !== 'secret') return
  bucket.accessKey = ''
  bucket.secretKey = ''
  bucket.credentialsSecretRef ??= { name: '', accessKeyKey: '', secretKeyKey: '' }
}

/** Whether the stored job sets the field, so there is an override to remove. */
export function hasOverride(stored: JobFields, field: Override): boolean {
  if (field === 'retention') return Object.values(stored.retention).some(value => value !== null)
  return stored[field] !== '' && stored[field] !== null
}

/**
 * Marks the override for removal on Save. The field takes the stored value again, so it is not
 * touched and Save sends the flag alone: the server refuses a flag together with a value.
 */
export function clearOverride(fields: JobFields, stored: JobFields, field: Override): void {
  if (field === 'retention') fields.retention = { ...stored.retention }
  else if (field === 'image') fields.image = stored.image
  else fields.deadlineSeconds = stored.deadlineSeconds
  fields[overrideFlags[field]] = true
}

/** Only the values that are set: the create body omits what the server defaults. */
function given<T extends object>(value: T): { [K in keyof T]?: Exclude<T[K], null | undefined> } {
  return Object.fromEntries(Object.entries(value).filter(([, entry]) => entry !== '' && entry !== null && entry !== undefined)) as { [K in keyof T]?: Exclude<T[K], null | undefined> }
}

/** The create body: the draft's common fields and the block of its type, empty values left out. */
export function createPayload(draft: JobDraft): CreateBackupJobPayload {
  const retention: Retention = given(draft.retention)
  const payload: CreateBackupJobPayload = {
    ...given({ namespace: draft.namespace, image: draft.image }),
    name: draft.name,
    type: draft.type,
    schedule: draft.schedule,
    repositoryRef: draft.repositoryRef,
  }
  if (draft.suspend) payload.suspend = true
  if (draft.deadlineSeconds !== null) payload.deadlineSeconds = draft.deadlineSeconds
  if (Object.keys(retention).length > 0) payload.retention = retention
  if (draft.type === 'psql') payload.psql = given(draft.psql)
  if (draft.type === 'pvc') payload.pvc = { ...given(draft.pvc), claimName: draft.pvc.claimName }
  if (draft.type === 's3') {
    const { accessKey, secretKey, credentialsSecretRef, ...bucket } = draft.s3
    payload.s3 = {
      ...given(bucket),
      ...(draft.s3Credentials === 'keys' ? { accessKey, secretKey } : {}),
      ...(draft.s3Credentials === 'secret' && credentialsSecretRef ? { credentialsSecretRef } : {}),
    }
  }
  return payload
}
