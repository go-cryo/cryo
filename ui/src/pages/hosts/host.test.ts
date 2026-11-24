import { expect, test } from 'bun:test'
import { inferHostType, objectNamePattern } from './host'

// The cases of internal/model/backend_test.go: the form shows the type the server will store.
test('inferHostType reads the type like the server', () => {
  expect(inferHostType('s3:https://bucket.s3.amazonaws.com/path')).toBe('s3')
  expect(inferHostType('sftp:user@host:/path')).toBe('sftp')
  expect(inferHostType('rest:https://backup.example.com/path')).toBe('rest')
  expect(inferHostType('/var/backups/restic')).toBe('local')
  expect(inferHostType('https://example.com')).toBe('local')
  expect(inferHostType('')).toBe('local')
})

test('objectNamePattern takes Kubernetes names only', () => {
  // The browser anchors a pattern attribute as ^(?:pattern)$ with the v flag.
  const name = new RegExp(`^(?:${objectNamePattern})$`, 'v')
  for (const ok of ['minio', 'a', 'backup-host.1']) expect(name.test(ok)).toBe(true)
  for (const bad of ['Minio', '-a', 'a-', 'a_b', '']) expect(name.test(bad)).toBe(false)
})
