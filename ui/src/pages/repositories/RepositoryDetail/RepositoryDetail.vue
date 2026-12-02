<script setup lang="ts">
// repositories.detail (DetailPage): one restic repository. Its record and the backup jobs that
// write to it are live; the health check and the snapshot list run restic, so they start only on
// request and answer in place (DESIGN.md direction 5). One failure, one retry: a refused read of
// the repository replaces the body.
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter, type RouteLocationRaw } from 'vue-router'
import { calls, live, reads } from '@/api/api'
import { ApiError } from '@/api/runtime'
import type { BackupJobItem, SnapshotItem } from '@/api/types'
import { useLive, useLiveConnection, useLivePair, useLiveStatus } from '@/api/vue'
import Badge from '@/ui/Badge/Badge.vue'
import Banner from '@/ui/Banner/Banner.vue'
import Button from '@/ui/Button/Button.vue'
import Card from '@/ui/Card/Card.vue'
import Dialog from '@/ui/Dialog/Dialog.vue'
import EmptyState from '@/ui/EmptyState/EmptyState.vue'
import Facts from '@/ui/Facts/Facts.vue'
import Icon from '@/ui/Icon/Icon.vue'
import Page from '@/ui/Page/Page.vue'
import PageHeader from '@/ui/PageHeader/PageHeader.vue'
import Skeleton from '@/ui/Skeleton/Skeleton.vue'
import Table, { type TableColumn, type TableSort } from '@/ui/Table/Table.vue'
import { toast } from '@/ui/Toast/toast'
import { useAgentAction } from '@/ui/agent/registry'
import { formatAge, formatBytes, formatDateTime } from '@/ui/format'
import { compareBy, reason, refParams, resticFailure, useOnDemand } from '../repository'
import { deleteRepository, repositoryCheck, snapshots as snapshotsAction } from './actions'
import { messages } from './messages'

/** The route passes its params as props (`props: true`). */
const props = defineProps<{ namespace: string; name: string }>()
const { t, locale } = useI18n({ useScope: 'global', messages })
const router = useRouter()
const pair = useLivePair()
const connection = useLiveConnection()
const params = () => ({ namespace: props.namespace, name: props.name })
const listRoute: RouteLocationRaw = { name: 'repositories' }
const initializationVariant = { pending: 'neutral', ready: 'success', failed: 'danger' } as const
const editRoute = computed((): RouteLocationRaw => ({ name: 'repository-edit', params: params() }))

const repository = useLive(live.repository, params)
const jobs = useLive(live.backupJobs, {})
const status = useLiveStatus()
const item = computed(() => repository.data.value)
const loading = computed(() => !repository.error.value && repository.loading.value)
const notFound = computed(() => repository.error.value instanceof ApiError && repository.error.value.code === 'not_found')
const refusal = computed(() => {
  const error = repository.error.value ?? jobs.error.value
  if (error instanceof ApiError && error.code === 'forbidden') return t('ui.forbidden')
  return error ? `${t('repositories.detail.loadFailed')} ${reason(error)}` : undefined
})
const stale = computed(() => status.value !== 'open' && item.value !== undefined)
function retry(): void {
  if (repository.error.value) repository.retry()
  if (jobs.error.value) jobs.retry()
}

const usedBy = computed((): BackupJobItem[] => (jobs.data.value?.items ?? [])
  .filter(job => job.repositoryRef === item.value?.id)
  .sort(compareBy({ key: 'name', direction: 'asc' }, ['namespace'])))
const jobColumns = computed((): TableColumn[] => [
  { key: 'name', label: t('repositories.detail.jobs.columns.name') },
  { key: 'type', label: t('repositories.detail.jobs.columns.type'), width: '9rem' },
  { key: 'schedule', label: t('repositories.detail.jobs.columns.schedule') },
])
const jobRoute = (job: BackupJobItem): RouteLocationRaw => ({ name: 'backupjob-detail', params: { namespace: job.namespace, name: job.name } })

// restic on request only: never on mount (the 26.10. OOM came from a check per repository at start).
const check = useOnDemand(signal => pair.value.client.read(reads.repositoryCheck, params(), { signal }))
const snapshots = useOnDemand(signal => pair.value.client.read(reads.snapshots, params(), { signal }))
const snapshotFailure = computed(() => resticFailure(snapshots.error.value, item.value?.initialization))
const initialization = computed(() => item.value?.initialization)
const snapshotSort = ref<TableSort>({ key: 'time', direction: 'desc' })
const snapshotRows = computed(() => [...(snapshots.data.value?.items ?? [])]
  .map(snapshot => ({ ...snapshot, size: snapshot.summary?.total_bytes_processed }))
  .sort(compareBy(snapshotSort.value)))
const snapshotColumns = computed((): TableColumn[] => [
  { key: 'id', label: t('repositories.detail.snapshots.columns.id'), width: '7rem' },
  { key: 'time', label: t('repositories.detail.snapshots.columns.time'), sortable: true },
  { key: 'hostname', label: t('repositories.detail.snapshots.columns.hostname'), sortable: true, hideOnPhone: true },
  { key: 'paths', label: t('repositories.detail.snapshots.columns.paths') },
  { key: 'tags', label: t('repositories.detail.snapshots.columns.tags'), hideOnPhone: true },
  { key: 'size', label: t('repositories.detail.snapshots.columns.size'), sortable: true, align: 'end' },
])
// Flush card with a frameless table, as every related list: only while the table is what the card shows.
const snapshotTable = computed(() => !snapshots.error.value && (snapshots.running.value || snapshotRows.value.length > 0))
const browseRoute = (snapshot: SnapshotItem): RouteLocationRaw => ({ name: 'snapshot-browse', params: { ...params(), snapshotId: snapshot.id } })

const confirming = ref(false)
const deleting = ref(false)
async function remove(): Promise<void> {
  const name = item.value?.name ?? props.name
  deleting.value = true
  try {
    await connection.value.call(calls.deleteRepository, params(), undefined)
    toast({ message: t('repositories.detail.deleted', { name }), variant: 'success' })
    confirming.value = false
    await router.push(listRoute)
  } catch (failure) {
    toast({ message: `${t('repositories.detail.deleteFailed', { name })} ${reason(failure as Error)}`, variant: 'danger' })
  } finally {
    deleting.value = false
  }
}

useAgentAction(repositoryCheck, () => check.run())
useAgentAction(snapshotsAction, () => snapshots.run())
useAgentAction(deleteRepository, () => remove())
</script>

<template>
  <Page data-page="repositories.detail">
    <PageHeader :title="item?.name ?? name" :back="listRoute" :back-label="t('repositories.detail.back')">
      <template #subtitle>
        <Badge v-if="item">{{ t(`repositories.detail.types.${item.type}`) }}</Badge>
        {{ namespace }}
      </template>
      <template v-if="item" #actions>
        <Button data-action="deleteRepository" @click="confirming = true">
          <template #icon><Icon name="trash" /></template>{{ t('repositories.detail.delete') }}
        </Button>
        <Button :to="editRoute"><template #icon><Icon name="pencil" /></template>{{ t('repositories.detail.edit') }}</Button>
      </template>
    </PageHeader>

    <EmptyState v-if="notFound" icon="database" :title="t('repositories.detail.notFound')" :description="t('repositories.detail.notFoundHint')">
      <template #action><Button :to="listRoute">{{ t('repositories.detail.back') }}</Button></template>
    </EmptyState>
    <Banner v-else-if="refusal" variant="danger">
      {{ refusal }}
      <template #action><Button size="sm" @click="retry">{{ t('ui.retry') }}</Button></template>
    </Banner>
    <template v-else>
      <Banner v-if="stale" icon="clock">{{ t('ui.stale') }}</Banner>
      <div class="columns">
        <Card :title="t('repositories.detail.details')" as="section">
          <Facts v-if="item">
            <template v-if="item.hostRef">
              <dt>{{ t('repositories.detail.fields.host') }}</dt>
              <dd><RouterLink :to="{ name: 'host-detail', params: refParams(item.hostRef) }">{{ item.hostRef }}</RouterLink></dd>
              <dt>{{ t('repositories.detail.fields.path') }}</dt>
              <dd><code>{{ item.path }}</code></dd>
            </template>
            <dt>{{ t('repositories.detail.fields.url') }}</dt>
            <dd><code>{{ item.url }}</code></dd>
            <dt>{{ t('repositories.detail.fields.initialization') }}</dt>
            <dd :data-initialization="item.initialization.state">
              <Badge :variant="initializationVariant[item.initialization.state]" dot>{{ t(`repositories.detail.initialization.${item.initialization.state}`) }}</Badge>
            </dd>
          </Facts>
          <template v-if="initialization?.state === 'failed'">
            <pre class="message">{{ initialization.lastError }}</pre>
            <p v-if="initialization.nextAttempt" class="note">{{ t('repositories.restic.nextAttempt', { age: formatAge(initialization.nextAttempt, locale) }) }}</p>
          </template>
          <p v-if="item && !item.hostRef" class="note">{{ t('repositories.detail.legacy') }}</p>
          <Skeleton v-if="loading" :lines="4" />
        </Card>

        <Card :title="t('repositories.detail.health.title')" as="section">
          <template #actions>
            <Button v-if="item" size="sm" data-action="repositoryCheck" :loading="check.running.value" @click="check.run()">
              <template #icon><Icon name="refresh" /></template>
              {{ check.data.value || check.error.value ? t('repositories.detail.health.again') : t('repositories.detail.health.run') }}
            </Button>
          </template>
          <div class="health" aria-live="polite">
            <template v-if="check.running.value">
              <Skeleton width="8rem" />
              <p class="note">{{ t('repositories.detail.health.running') }}</p>
            </template>
            <Banner v-else-if="check.error.value" variant="danger">{{ t('repositories.detail.health.error') }} {{ reason(check.error.value) }}</Banner>
            <template v-else-if="check.data.value">
              <p class="result">
                <Badge :variant="check.data.value.ok ? 'success' : 'danger'" dot>
                  {{ check.data.value.ok ? t('repositories.detail.health.ok') : t('repositories.detail.health.failed') }}
                </Badge>
                <span v-if="check.at.value" class="note">{{ t('repositories.detail.health.checkedAt', { age: formatAge(check.at.value, locale) }) }}</span>
              </p>
              <pre v-if="check.data.value.message" class="message">{{ check.data.value.message }}</pre>
            </template>
            <p v-else class="note">{{ t('repositories.detail.health.intro') }}</p>
          </div>
        </Card>
      </div>

      <Card v-if="item" :title="t('repositories.detail.snapshots.title')" as="section" :flush="snapshotTable">
        <template #actions>
          <span v-if="snapshots.at.value && !snapshots.running.value" class="note">{{ t('repositories.detail.snapshots.readAt', { age: formatAge(snapshots.at.value, locale) }) }}</span>
          <Button size="sm" data-action="snapshots" :loading="snapshots.running.value" @click="snapshots.run()">
            <template #icon><Icon name="refresh" /></template>
            {{ snapshots.data.value || snapshots.error.value ? t('repositories.detail.snapshots.refresh') : t('repositories.detail.snapshots.list') }}
          </Button>
        </template>
        <Banner v-if="snapshotFailure === 'initializing'" icon="clock">
          {{ t('repositories.restic.initializing') }}
          <template #action><Button size="sm" @click="snapshots.run()">{{ t('ui.retry') }}</Button></template>
        </Banner>
        <Banner v-else-if="snapshotFailure === 'initializationFailed'" variant="danger">
          {{ t('repositories.detail.snapshots.error') }} {{ t('repositories.restic.initializationFailed') }} {{ initialization?.lastError }}
          <template v-if="initialization?.nextAttempt">{{ t('repositories.restic.nextAttempt', { age: formatAge(initialization.nextAttempt, locale) }) }}</template>
          <template #action><Button size="sm" @click="snapshots.run()">{{ t('ui.retry') }}</Button></template>
        </Banner>
        <Banner v-else-if="snapshots.error.value" variant="danger">
          {{ t('repositories.detail.snapshots.error') }}
          <template v-if="snapshotFailure === 'unreachable'">{{ t('repositories.restic.unreachable') }}</template>
          <template v-else-if="snapshotFailure === 'notFound'">{{ t('repositories.detail.snapshots.notFound') }}</template>
          <template v-else>{{ reason(snapshots.error.value) }}</template>
          <template #action><Button size="sm" @click="snapshots.run()">{{ t('ui.retry') }}</Button></template>
        </Banner>
        <p v-else-if="!snapshots.data.value && !snapshots.running.value" class="note">{{ t('repositories.detail.snapshots.intro') }}</p>
        <EmptyState v-else-if="snapshots.data.value && snapshotRows.length === 0 && !snapshots.running.value" icon="archive"
          :title="t('repositories.detail.snapshots.emptyTitle')" :description="t('repositories.detail.snapshots.emptyDescription')" />
        <Table v-else v-model:sort="snapshotSort" :columns="snapshotColumns" :rows="snapshotRows" row-key="id" frameless
          :loading="snapshots.running.value && snapshotRows.length === 0" :loading-rows="3" :caption="snapshotSort.key === 'time' && snapshotSort.direction === 'desc' ? t('repositories.detail.snapshots.caption') : t('repositories.detail.snapshots.title')"
          @row-click="row => router.push(browseRoute(row))">
          <template #cell-id="{ row }">
            <RouterLink :to="browseRoute(row)" :aria-label="`${t('repositories.detail.snapshots.browse')} ${row.id}`"><code>{{ row.id.slice(0, 8) }}</code></RouterLink>
          </template>
          <template #cell-time="{ row }">
            <span class="when">{{ formatDateTime(row.time, locale) }} <span class="note">{{ formatAge(row.time, locale) }}</span></span>
          </template>
          <template #cell-paths="{ row }"><code v-for="path in row.paths ?? []" :key="path" class="path">{{ path }}</code></template>
          <template #cell-tags="{ row }"><span class="tags"><Badge v-for="tag in row.tags ?? []" :key="tag" size="sm">{{ tag }}</Badge></span></template>
          <template #cell-size="{ row }">{{ row.size === undefined ? '' : formatBytes(row.size, locale) }}</template>
        </Table>
      </Card>

      <Card v-if="item" :title="t('repositories.detail.jobs.title')" as="section" :flush="!jobs.data.value || usedBy.length > 0">
        <p v-if="jobs.data.value && usedBy.length === 0" class="note">{{ t('repositories.detail.jobs.empty') }}</p>
        <Table v-else :columns="jobColumns" :rows="usedBy" row-key="id" frameless :loading="!jobs.error.value && jobs.loading.value" :loading-rows="2"
          :caption="t('repositories.detail.jobs.caption')" @row-click="row => router.push(jobRoute(row))">
          <template #cell-name="{ row }"><RouterLink :to="jobRoute(row)">{{ row.name }}</RouterLink></template>
          <template #cell-type="{ row }"><Badge>{{ t(`repositories.detail.jobs.types.${row.type}`) }}</Badge></template>
          <template #cell-schedule="{ row }"><code>{{ row.schedule }}</code></template>
        </Table>
      </Card>
    </template>

    <Dialog v-model="confirming" variant="danger" size="sm" :title="t('repositories.detail.deleteTitle', { name: item?.name ?? name })"
      :description="t('repositories.detail.deleteDescription')" :persistent="deleting">
      <p>{{ t('repositories.detail.deleteUsedBy', { n: usedBy.length, names: usedBy.map(job => job.name).join(', ') }, usedBy.length) }}</p>
      <template #actions>
        <Button :disabled="deleting" @click="confirming = false">{{ t('ui.cancel') }}</Button>
        <Button variant="danger" data-action="deleteRepository" :loading="deleting" @click="remove">{{ t('repositories.detail.deleteConfirm') }}</Button>
      </template>
    </Dialog>
  </Page>
</template>

<style scoped>
/* Details and health side by side, the tables below at full width: a Table under 48rem of its own width turns into cards. */
.columns { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 24rem), 1fr)); gap: var(--ui-space-6); align-items: start; }
.note { color: var(--ui-muted); font-size: var(--ui-text-sm); }
.ui-facts + .note { margin-top: var(--ui-space-4); }
.health { display: flex; flex-direction: column; gap: var(--ui-space-3); }
.result { display: flex; flex-wrap: wrap; align-items: center; gap: var(--ui-space-3); }
.message { margin: 0; padding: var(--ui-space-3); background: var(--ui-sunk); border-radius: var(--ui-radius-control); font-size: var(--ui-text-xs); white-space: pre-wrap; overflow-wrap: anywhere; max-height: 16rem; overflow: auto; }
.when { display: inline-flex; flex-wrap: wrap; column-gap: var(--ui-space-2); }
.when .note { white-space: nowrap; }
.path { display: block; overflow-wrap: anywhere; }
.tags { display: inline-flex; flex-wrap: wrap; gap: var(--ui-space-1); }
</style>
