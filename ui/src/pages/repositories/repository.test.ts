import { describe, expect, test } from 'bun:test'
import { ApiError } from '@/api/runtime'
import { compareBy, matchesSearch, pathSegments, refParams, resticFailure, resticURL } from './repository'

describe('matchesSearch', () => {
  const row = { name: 'nextcloud', namespace: 'backup', url: 's3:https://store.example/bucket', size: 7 }
  test('every word must match some text value, ignoring case', () => {
    expect(matchesSearch(row, '')).toBe(true)
    expect(matchesSearch(row, 'NEXT backup')).toBe(true)
    expect(matchesSearch(row, 'next other')).toBe(false)
  })
  test('numbers are not searched', () => {
    expect(matchesSearch(row, '7')).toBe(false)
  })
})

describe('compareBy', () => {
  const rows = [
    { name: 'b', namespace: 'x', size: 10 },
    { name: 'a', namespace: 'y', size: 9 },
    { name: 'a', namespace: 'x', size: 100 },
  ]
  test('text ascending with tie-breakers', () => {
    expect([...rows].sort(compareBy({ key: 'name', direction: 'asc' }, ['namespace'])).map(row => `${row.name}${row.namespace}`)).toEqual(['ax', 'ay', 'bx'])
  })
  test('numbers by value, descending', () => {
    expect([...rows].sort(compareBy({ key: 'size', direction: 'desc' })).map(row => row.size)).toEqual([100, 10, 9])
  })
})

test('refParams splits namespace/name', () => {
  expect(refParams('backup/minio')).toEqual({ namespace: 'backup', name: 'minio' })
})

test('pathSegments lists the root and every ancestor', () => {
  expect(pathSegments('/')).toEqual([{ name: '/', path: '/' }])
  expect(pathSegments('/data/db/')).toEqual([{ name: '/', path: '/' }, { name: 'data', path: '/data' }, { name: 'db', path: '/data/db' }])
})

test('resticURL joins like the server', () => {
  expect(resticURL({ type: 's3', baseUrl: 's3:https://store.example/' }, '/bucket/daily')).toBe('s3:https://store.example/bucket/daily')
  expect(resticURL({ type: 'sftp', baseUrl: 'sftp:backup@host:' }, 'daily')).toBe('sftp:backup@host:daily')
  expect(resticURL({ type: 'local', baseUrl: '/srv/restic' }, '')).toBe('/srv/restic')
})

test('resticFailure words the restic read refusals by code', () => {
  const refusal = (status: number, code: string): ApiError => new ApiError(status, { code, message: 'fixed text' })
  expect(resticFailure(refusal(409, 'in_progress'))).toBe('initializing')
  expect(resticFailure(refusal(409, 'conflict'))).toBe('unreachable')
  expect(resticFailure(refusal(409, 'conflict'), { state: 'ready' })).toBe('unreachable')
  expect(resticFailure(refusal(409, 'conflict'), { state: 'failed', lastError: 'permission denied' })).toBe('initializationFailed')
  expect(resticFailure(refusal(409, 'in_progress'), { state: 'pending' })).toBe('initializing')
  expect(resticFailure(refusal(404, 'not_found'))).toBe('notFound')
  expect(resticFailure(refusal(500, 'internal'))).toBeUndefined()
  expect(resticFailure(undefined)).toBeUndefined()
})
