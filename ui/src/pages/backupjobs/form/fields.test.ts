import { describe, expect, test } from 'bun:test'
import type { BackupJobItem } from '@/api/types'
import { createPayload, emptyDraft, jobFields } from './fields'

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

describe('jobFields', () => {
  test('carries the full block of the type so an update replaces it unchanged', () => {
    const job: BackupJobItem = {
      id: 'ns/b', name: 'b', namespace: 'ns', type: 's3', schedule: '@daily', suspend: false, repositoryRef: 'ns/repo', createdAt: '2026-11-25T00:00:00Z',
      s3: { endpoint: 'e', bucket: 'b', credentialsSecretRef: { name: 'c', accessKeyKey: 'a', secretKeyKey: 's' }, stagingSize: '2Gi' },
    }
    expect(jobFields(job)).toEqual({
      schedule: '@daily', suspend: false, repositoryRef: 'ns/repo', image: '', deadlineSeconds: null,
      retention: { keepLast: null, keepDaily: null, keepWeekly: null, keepMonthly: null },
      s3: { endpoint: 'e', bucket: 'b', credentialsSecretRef: { name: 'c', accessKeyKey: 'a', secretKeyKey: 's' }, accessKey: '', secretKey: '', stagingVolume: 'pvc', stagingSize: '2Gi', stagingStorageClassName: '' },
    })
  })
})
