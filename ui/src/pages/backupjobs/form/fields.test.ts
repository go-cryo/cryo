import { describe, expect, test } from 'bun:test'
import type { BackupJobItem } from '@/api/types'
import { chooseS3Credentials, clearOverride, createPayload, emptyDraft, hasOverride, jobFields } from './fields'

const defaultRetention = { keepLast: 1, keepDaily: 7, keepWeekly: 4, keepMonthly: 12 }

describe('createPayload', () => {
  test('sends the chosen type block only and leaves empty values out', () => {
    const draft = emptyDraft()
    Object.assign(draft, { name: 'db', type: 'psql', schedule: '0 2 * * *', repositoryRef: 'ns/repo' })
    Object.assign(draft.psql, { hostname: 'pg', username: 'app', database: 'orders', password: 'secret' })
    draft.retention.keepLast = 3
    draft.s3.bucket = 'typed before the type switch'
    expect(createPayload(draft)).toEqual({
      name: 'db', type: 'psql', schedule: '0 2 * * *', repositoryRef: 'ns/repo', retention: { keepLast: 3 },
      psql: { hostname: 'pg', port: 5432, username: 'app', database: 'orders', password: 'secret', stagingVolume: 'pvc' },
    })
  })

  test('s3 sends keys or a Secret reference, never both', () => {
    const draft = emptyDraft()
    Object.assign(draft, { name: 'b', type: 's3', schedule: '@daily', repositoryRef: 'ns/repo', deadlineSeconds: 600 })
    Object.assign(draft.s3, { endpoint: 'https://s3.example.com', bucket: 'data', accessKey: 'a', secretKey: 's', stagingVolume: 'emptyDir', stagingSize: '5Gi' })
    draft.s3.credentialsSecretRef = { name: 'creds', accessKeyKey: 'id', secretKeyKey: 'key' }
    expect(createPayload(draft).s3).toEqual({ endpoint: 'https://s3.example.com', bucket: 'data', accessKey: 'a', secretKey: 's', stagingVolume: 'emptyDir', stagingSize: '5Gi' })
    expect(createPayload(draft).deadlineSeconds).toBe(600)
    draft.s3Credentials = 'secret'
    expect(createPayload(draft).s3).toEqual({ endpoint: 'https://s3.example.com', bucket: 'data', credentialsSecretRef: { name: 'creds', accessKeyKey: 'id', secretKeyKey: 'key' }, stagingVolume: 'emptyDir', stagingSize: '5Gi' })
  })
})

describe('chooseS3Credentials', () => {
  test('naming a Secret drops the typed keys, so the edit body keeps the chosen reference', () => {
    const fields = jobFields({ id: 'ns/b', name: 'b', namespace: 'ns', type: 's3', schedule: '@daily', repositoryRef: 'ns/repo', suspend: false, s3: { endpoint: 'https://s3.example.com', bucket: 'data' } } as BackupJobItem)
    const bucket = fields.s3!
    Object.assign(bucket, { accessKey: 'typed', secretKey: 'then abandoned' })
    chooseS3Credentials(bucket, 'secret')
    bucket.credentialsSecretRef = { name: 'selected-secret', accessKeyKey: 'id', secretKeyKey: 'key' }
    expect(bucket).toMatchObject({ accessKey: '', secretKey: '', credentialsSecretRef: { name: 'selected-secret', accessKeyKey: 'id', secretKeyKey: 'key' } })
  })
})

describe('jobFields', () => {
  test('carries the full block of the type so an update replaces it unchanged', () => {
    const job: BackupJobItem = {
      id: 'ns/b', name: 'b', namespace: 'ns', type: 's3', schedule: '@daily', suspend: false, repositoryRef: 'ns/repo', createdAt: '2026-11-25T00:00:00Z', effectiveRetention: defaultRetention,
      s3: { endpoint: 'e', bucket: 'b', credentialsSecretRef: { name: 'c', accessKeyKey: 'a', secretKeyKey: 's' }, stagingSize: '2Gi' },
    }
    expect(jobFields(job)).toEqual({
      type: 's3', schedule: '@daily', suspend: false, repositoryRef: 'ns/repo', image: '', deadlineSeconds: null,
      retention: { keepLast: null, keepDaily: null, keepWeekly: null, keepMonthly: null },
      clearImage: false, clearRetention: false, clearDeadlineSeconds: false,
      s3: { endpoint: 'e', bucket: 'b', credentialsSecretRef: { name: 'c', accessKeyKey: 'a', secretKeyKey: 's' }, accessKey: '', secretKey: '', stagingVolume: 'pvc', stagingSize: '2Gi', stagingStorageClassName: '' },
    })
  })

  // A GitOps config that misses its block or its type is repaired through the edit form (dual minor 9).
  const broken = (extra: Partial<BackupJobItem>): BackupJobItem => ({
    id: 'ns/x', name: 'x', namespace: 'ns', type: 'pvc', schedule: '', suspend: false, repositoryRef: '', createdAt: '2026-11-25T00:00:00Z', effectiveRetention: defaultRetention, configError: 'invalid', ...extra,
  })

  test('a config that misses the block of its type gets that block empty, and only that one', () => {
    const fields = jobFields(broken({}))
    expect(fields.pvc).toEqual({ claimName: '', volumeSnapshotClassName: '', snapshotRetention: null, stagingStorageClassName: '', stagingAccessMode: '' })
    expect(fields.psql).toBeUndefined()
    expect(fields.s3).toBeUndefined()
  })

  test('a config without a known type gets every block, for the type the operator picks', () => {
    for (const type of ['', 'tape']) {
      const fields = jobFields(broken({ type: type as BackupJobItem['type'] }))
      expect(fields.type as string).toBe(type)
      expect([fields.psql?.port, fields.s3?.bucket, fields.pvc?.claimName]).toEqual([5432, '', ''])
    }
  })

  test('a valid job keeps its own block, the others stay absent', () => {
    const { configError: _, ...valid } = broken({ schedule: '@daily', repositoryRef: 'ns/repo', pvc: { claimName: 'data' } })
    const fields = jobFields(valid)
    expect(fields.pvc?.claimName).toBe('data')
    expect([fields.psql, fields.s3]).toEqual([undefined, undefined])
  })
})

describe('overrides', () => {
  const job: BackupJobItem = {
    id: 'ns/db', name: 'db', namespace: 'ns', type: 'pvc', schedule: '@daily', suspend: false, repositoryRef: 'ns/repo', createdAt: '2026-11-25T00:00:00Z', effectiveRetention: defaultRetention,
    image: 'worker:1', deadlineSeconds: 600, retention: { keepDaily: 7 }, pvc: { claimName: 'data' },
  }

  test('a field the stored job sets is an override, an empty one is not', () => {
    const stored = jobFields(job)
    expect([hasOverride(stored, 'image'), hasOverride(stored, 'retention'), hasOverride(stored, 'deadlineSeconds')]).toEqual([true, true, true])
    const { image, deadlineSeconds, retention, ...rest } = job
    const bare = jobFields(rest)
    expect([hasOverride(bare, 'image'), hasOverride(bare, 'retention'), hasOverride(bare, 'deadlineSeconds')]).toEqual([false, false, false])
  })

  test('clearing sets the flag and puts the stored value back, so the flag never goes out with a value', () => {
    const stored = jobFields(job)
    const fields = jobFields(job)
    Object.assign(fields, { image: 'typed:2', deadlineSeconds: 30 })
    fields.retention.keepLast = 3
    for (const field of ['image', 'retention', 'deadlineSeconds'] as const) clearOverride(fields, stored, field)
    expect(fields).toEqual({ ...stored, clearImage: true, clearRetention: true, clearDeadlineSeconds: true })
    fields.retention.keepLast = 9
    expect(stored.retention.keepLast).toBeNull()
  })
})
