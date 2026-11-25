// Client-side search, sort and path helpers of the repositories pages: the typed live lists and
// the restic reads carry no server filter, sort or paging (DESIGN.md exceptions).
import { onScopeDispose, ref, shallowRef } from 'vue'
import { ApiError, type NetworkError } from '@/api/runtime'
import type { HostItem, InitializationItem } from '@/api/types'
import type { TableSort } from '@/ui/Table/Table.vue'

/** True when every word of search is in one of the row's text values, ignoring case. */
export function matchesSearch(row: object, search: string): boolean {
  const words = search.trim().toLowerCase().split(/\s+/).filter(Boolean)
  const text = Object.values(row).filter(value => typeof value === 'string').join(' ').toLowerCase()
  return words.every(word => text.includes(word))
}

/** A comparator for sort, numbers by value and the rest as text; ties go to the keys in then, ascending. */
export function compareBy<Row extends object>(sort: TableSort, then: string[] = []): (a: Row, b: Row) => number {
  const value = (row: Row, key: string): unknown => (row as Record<string, unknown>)[key]
  const compare = (a: unknown, b: unknown): number =>
    typeof a === 'number' && typeof b === 'number' ? a - b : String(a ?? '').localeCompare(String(b ?? ''), undefined, { numeric: true })
  const direction = sort.direction === 'asc' ? 1 : -1
  return (a, b) => {
    const first = compare(value(a, sort.key), value(b, sort.key)) * direction
    if (first !== 0) return first
    for (const key of then) {
      const next = compare(value(a, key), value(b, key))
      if (next !== 0) return next
    }
    return 0
  }
}

/** "namespace/name" as the route params of a detail page. */
export function refParams(ref: string): { namespace: string; name: string } {
  const [namespace = '', name = ''] = ref.split('/')
  return { namespace, name }
}

/** The server's reason for a refusal, for after the page's own sentence; a 500 says nothing beyond "internal error". */
export function reason(error: Error): string {
  return error instanceof ApiError && error.code === 'internal' ? '' : error.message
}

/** What a failed restic read (snapshots, browse) means, by its code; undefined for any other failure. */
export type ResticFailure = 'initializing' | 'initializationFailed' | 'unreachable' | 'notFound'

/**
 * The server answers 409 in_progress while it still initializes the repository, 409 conflict when
 * its initialization failed (the repository read's initialization says so) or the repository is
 * missing on its host or the password is wrong, 404 not_found for an unknown snapshot (or
 * repository). Those bodies carry a fixed text only, so the page words them per code.
 */
export function resticFailure(error: Error | undefined, initialization?: InitializationItem): ResticFailure | undefined {
  if (!(error instanceof ApiError)) return undefined
  if (error.code === 'in_progress') return 'initializing'
  if (error.code === 'conflict') return initialization?.state === 'failed' ? 'initializationFailed' : 'unreachable'
  if (error.code === 'not_found') return 'notFound'
  return undefined
}

/** The restic read failures' words, merged into the repository pages' messages under `repositories.restic`. */
export const resticMessages = {
  initializing: 'Repository is still being initialized. Cryo creates it on its host right after it is added or its path changes; try again in a moment.',
  initializationFailed: 'Cryo could not create the repository on its host:',
  nextAttempt: 'It tries again {age}.',
  unreachable: 'The repository is missing on its host, or its password is wrong.',
}

/** The URL the server builds from a host and a path (internal/repository resticURL), for the form's preview. */
export function resticURL(host: Pick<HostItem, 'type' | 'baseUrl'>, path: string): string {
  const base = host.baseUrl.replace(/\/+$/, '')
  const rest = path.replace(/^\/+/, '')
  if (rest === '') return base
  return host.type === 'sftp' && base.endsWith(':') ? base + rest : `${base}/${rest}`
}

/** The breadcrumb of a snapshot directory: every ancestor of path with its full path, the root first. */
export function pathSegments(path: string): { name: string; path: string }[] {
  const parts = path.split('/').filter(Boolean)
  return [{ name: '/', path: '/' }, ...parts.map((name, index) => ({ name, path: `/${parts.slice(0, index + 1).join('/')}` }))]
}

/**
 * A read that runs only when run() is called (restic check, snapshots, ls: never live, never on
 * mount). A new run aborts the one before and its answer; leaving the page aborts it too, which
 * cancels the restic process on the server.
 */
export function useOnDemand<Data>(read: (signal: AbortSignal) => Promise<Data>) {
  const data = shallowRef<Data>()
  const error = shallowRef<ApiError | NetworkError>()
  const running = ref(false)
  /** When the last answer arrived. */
  const at = shallowRef<Date>()
  let current: AbortController | undefined
  async function run(): Promise<void> {
    current?.abort()
    const mine = new AbortController()
    current = mine
    running.value = true
    error.value = undefined
    try {
      const answer = await read(mine.signal)
      if (current !== mine) return
      data.value = answer
      at.value = new Date()
    } catch (failure) {
      if (current === mine) error.value = failure as ApiError | NetworkError
    } finally {
      if (current === mine) running.value = false
    }
  }
  onScopeDispose(() => current?.abort())
  return { data, error, running, at, run }
}
