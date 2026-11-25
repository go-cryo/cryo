import { expect, test } from 'bun:test'
import { fieldRoot, fieldValue } from './fieldPath'

test('a nested path belongs to its top-level field', () => {
  expect(fieldRoot('psql.stagingVolume')).toBe('psql')
  expect(fieldRoot('schedule')).toBe('schedule')
})

test('a path resolves into nested values and stops where the record ends', () => {
  const values = { schedule: '0 2 * * *', psql: { stagingVolume: 'pvc' }, s3: null }
  expect(fieldValue(values, 'schedule')).toBe('0 2 * * *')
  expect(fieldValue(values, 'psql.stagingVolume')).toBe('pvc')
  expect(fieldValue(values, 'psql.missing')).toBeUndefined()
  expect(fieldValue(values, 's3.bucket')).toBeUndefined()
})
