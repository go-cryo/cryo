import { describe, expect, test } from 'bun:test'
import { duration, normalizeRetention } from './settings'

describe('normalizeRetention', () => {
  test('fixed key order, zeros dropped', () => {
    expect(JSON.stringify(normalizeRetention({ keepMonthly: 6, keepLast: 0, keepDaily: 7 }))).toBe('{"keepDaily":7,"keepMonthly":6}')
    expect(normalizeRetention({})).toEqual({})
  })
})

describe('duration', () => {
  test('largest unit reached', () => {
    expect(duration(604800, 'en')).toBe('7 days')
    expect(duration(7200, 'en')).toBe('2 hours')
    expect(duration(90, 'en')).toBe('1.5 minutes')
    expect(duration(45, 'en')).toBe('45 seconds')
    expect(duration(0, 'en')).toBe('0 seconds')
  })
})
