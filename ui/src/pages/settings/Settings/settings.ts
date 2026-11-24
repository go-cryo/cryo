// The settings form's value handling (Settings.vue): the retention policy and readable durations.
import type { Retention } from '@/api/types'
import { formatNumber } from '@/ui/format'

export const retentionKeys = ['keepLast', 'keepDaily', 'keepWeekly', 'keepMonthly'] as const

/** The policy with its keys in one order and without zeros, so an edit that ends where it began is no change. */
export function normalizeRetention(policy: Retention): Retention {
  return Object.fromEntries(retentionKeys.flatMap(key => (policy[key] ? [[key, policy[key]]] : []))) as Retention
}

/** "7 days", "2 hours", "1.5 minutes", "45 seconds": the largest unit the value reaches, at most one decimal. */
export function duration(seconds: number, locale: string): string {
  const units = [['day', 86400], ['hour', 3600], ['minute', 60]] as const
  const [unit, size] = units.find(([, size]) => seconds >= size) ?? ['second', 1]
  return formatNumber(seconds / size, locale, { style: 'unit', unit, unitDisplay: 'long', maximumFractionDigits: 1 })
}
