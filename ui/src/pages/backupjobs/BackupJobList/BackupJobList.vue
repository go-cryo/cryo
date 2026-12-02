<script setup lang="ts">
// backupjobs.list (DESIGN.md exception, closest ListPage): every backup job of the watched
// namespace as a typed live list, searched and sorted on the client (no livewire Resource for
// Kubernetes objects). A row opens the job. The last run column shows lastRun: the run in progress,
// else the newest finished one.
import { computed, onScopeDispose, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRouter, type RouteLocationRaw } from 'vue-router'
import { live } from '@/api/api'
import { ApiError } from '@/api/runtime'
import type { BackupJobItem } from '@/api/types'
import { useLive, useLiveStatus } from '@/api/vue'
import Badge from '@/ui/Badge/Badge.vue'
import Banner from '@/ui/Banner/Banner.vue'
import Button from '@/ui/Button/Button.vue'
import EmptyState from '@/ui/EmptyState/EmptyState.vue'
import Icon from '@/ui/Icon/Icon.vue'
import Input from '@/ui/Input/Input.vue'
import Page from '@/ui/Page/Page.vue'
import PageHeader from '@/ui/PageHeader/PageHeader.vue'
import Table, { type TableColumn, type TableSort } from '@/ui/Table/Table.vue'
import { formatAge, formatDateTime } from '@/ui/format'
import { knownType, repositoryRoute, runTone } from '../backupjobs'
import { messages } from './messages'
import { reason } from '../../repositories/repository'

const { t, locale } = useI18n({ useScope: 'global', messages })
const router = useRouter()
const jobs = useLive(live.backupJobs)
const status = useLiveStatus()
const stale = computed(() => status.value !== 'open' && jobs.data.value !== undefined)
const loading = computed(() => !jobs.error.value && jobs.loading.value)
const all = computed(() => jobs.data.value?.items ?? [])

// "in 3 hours" moves with the clock, not with a push.
const now = ref(new Date())
const tick = setInterval(() => (now.value = new Date()), 30_000)
onScopeDispose(() => clearInterval(tick))

const search = ref('')
const sort = ref<TableSort>({ key: 'name', direction: 'asc' })
const sortValue: Record<string, (job: BackupJobItem) => string | number> = {
  name: job => job.id,
  namespace: job => `${job.namespace}/${job.name}`,
  type: job => `${job.type}/${job.id}`,
  repositoryRef: job => job.repositoryRef,
  lastRun: job => (job.lastRun?.startTime ? Date.parse(job.lastRun.startTime) : 0),
  // Suspended and unscheduled jobs last.
  nextRun: job => (job.nextRun && !job.suspend ? Date.parse(job.nextRun) : Infinity),
}
const rows = computed(() => {
  const needle = search.value.trim().toLowerCase()
  const found = needle === '' ? all.value : all.value.filter(job => [job.id, job.type, job.repositoryRef, job.schedule].some(text => text.toLowerCase().includes(needle)))
  const value = sortValue[sort.value.key] ?? sortValue['name']!
  const direction = sort.value.direction === 'asc' ? 1 : -1
  return [...found].sort((a, b) => (value(a) < value(b) ? -direction : value(a) > value(b) ? direction : 0))
})

const columns = computed((): TableColumn[] => [
  { key: 'name', label: t('backupjobs.job.fields.name'), sortable: true },
  { key: 'namespace', label: t('backupjobs.job.fields.namespace'), sortable: true, hideOnPhone: true },
  { key: 'type', label: t('backupjobs.job.fields.type'), sortable: true, width: '8rem' },
  { key: 'schedule', label: t('backupjobs.job.fields.schedule'), hideOnPhone: true },
  { key: 'repositoryRef', label: t('backupjobs.job.fields.repositoryRef'), sortable: true, hideOnPhone: true },
  { key: 'lastRun', label: t('backupjobs.job.fields.lastRun'), sortable: true },
  { key: 'nextRun', label: t('backupjobs.job.fields.nextRun'), sortable: true },
])

const detail = (job: BackupJobItem): RouteLocationRaw => ({ name: 'backupjob-detail', params: { namespace: job.namespace, name: job.name } })
const open = (job: BackupJobItem): void => { void router.push(detail(job)) }
</script>

<template>
  <Page data-page="backupjobs.list" width="full">
    <PageHeader :title="t('backupjobs.list.title')" :subtitle="all.length > 0 ? t('backupjobs.list.subtitle', { n: all.length }, all.length) : undefined">
      <template #actions>
        <Button variant="primary" :to="{ name: 'backupjob-add' }">
          <template #icon><Icon name="plus" /></template>{{ t('backupjobs.list.add') }}
        </Button>
      </template>
    </PageHeader>

    <Banner v-if="jobs.error.value" variant="danger">
      {{ jobs.error.value instanceof ApiError && jobs.error.value.code === 'forbidden' ? t('ui.forbidden') : `${t('backupjobs.list.loadFailed')} ${reason(jobs.error.value)}` }}
      <template #action><Button size="sm" @click="jobs.retry()">{{ t('ui.retry') }}</Button></template>
    </Banner>
    <EmptyState v-else-if="!loading && all.length === 0" icon="archive" :title="t('backupjobs.list.empty')" :description="t('backupjobs.list.emptyHint')">
      <template #action>
        <Button :to="{ name: 'backupjob-add' }"><template #icon><Icon name="plus" /></template>{{ t('backupjobs.list.add') }}</Button>
      </template>
    </EmptyState>
    <template v-else>
      <Banner v-if="stale" icon="clock">{{ t('ui.stale') }}</Banner>
      <div class="toolbar">
        <Input v-model="search" type="search" name="search" :aria-label="t('backupjobs.list.searchLabel')" :placeholder="t('backupjobs.list.searchPlaceholder')" class="search">
          <template #prefix><Icon name="search" /></template>
        </Input>
      </div>
      <Table v-model:sort="sort" :columns="columns" :rows="rows" row-key="id" :loading="loading" :caption="t('backupjobs.list.title')" @row-click="open">
        <template #cell-name="{ row }">
          <RouterLink :to="detail(row)" class="name">{{ row.name }}</RouterLink>
          <!-- An invalid config is not scheduled and cannot run: the row says so and why. -->
          <span v-if="row.configError" class="config-error" data-config-error>
            <Badge variant="danger" dot>{{ t('backupjobs.job.invalidConfig') }}</Badge>
            <span class="config-error__message">{{ row.configError }}</span>
          </span>
          <!-- A warning does not stop the job; the badge says what, the line with which other jobs. -->
          <span v-for="warning in row.warnings ?? []" :key="warning.code" class="config-error" :data-warning="warning.code">
            <Badge variant="warning" dot>{{ t(`backupjobs.job.warnings.${warning.code}`, t('backupjobs.job.warnings.other')) }}</Badge>
            <span class="config-error__message">{{ warning.jobs?.length ? t('backupjobs.list.sharedWith', { jobs: warning.jobs.join(', ') }) : warning.message }}</span>
          </span>
        </template>
        <template #cell-lastRun="{ row }">
          <span v-if="row.lastRun" class="run">
            <Badge :variant="runTone[row.lastRun.status]" dot>{{ t(`backupjobs.job.runStatus.${row.lastRun.status}`) }}</Badge>
            <time v-if="row.lastRun.startTime" :datetime="row.lastRun.startTime" :title="formatDateTime(row.lastRun.startTime, locale)">{{ formatAge(row.lastRun.startTime, locale, now) }}</time>
          </span>
          <span v-else class="never">{{ t('backupjobs.list.never') }}</span>
        </template>
        <template #cell-type="{ row }"><Badge v-if="knownType(row.type)">{{ t(`backupjobs.job.types.${row.type}`) }}</Badge></template>
        <!-- A long reference breaks after the namespace, never inside a name; an invalid config's reference may name no repository to link. -->
        <template #cell-repositoryRef="{ row }">
          <component :is="repositoryRoute(row.repositoryRef) ? RouterLink : 'span'" :to="repositoryRoute(row.repositoryRef)" class="ref"><template v-for="(part, index) in row.repositoryRef.split('/')" :key="index"><template v-if="index > 0">/<wbr></template><span>{{ part }}</span></template></component>
        </template>
        <template #cell-schedule="{ row }"><code>{{ row.schedule }}</code></template>
        <template #cell-nextRun="{ row }">
          <Badge v-if="row.suspend" variant="warning">{{ t('backupjobs.job.suspended') }}</Badge>
          <time v-else-if="row.nextRun" :datetime="row.nextRun" :title="formatDateTime(row.nextRun, locale)">{{ formatAge(row.nextRun, locale, now) }}</time>
          <Badge v-else variant="warning">{{ t('backupjobs.list.unscheduled') }}</Badge>
        </template>
        <template #empty>
          <EmptyState :title="t('backupjobs.list.noMatch', { search })">
            <template #action><Button @click="search = ''">{{ t('ui.clearSearch') }}</Button></template>
          </EmptyState>
        </template>
      </Table>
    </template>
  </Page>
</template>

<style scoped>
.toolbar { display: flex; flex-wrap: wrap; gap: var(--ui-space-3); }
.search { flex: 0 1 24rem; }
.name { font-weight: var(--ui-weight-medium); }
/* The run's state over its age, in every row alike, rather than side by side where the column allows. */
.run { display: inline-flex; flex-direction: column; align-items: flex-start; gap: var(--ui-space-1); }
.run time { color: var(--ui-muted); font-size: var(--ui-text-xs); }
.ref span, code, time { white-space: nowrap; }
.never { color: var(--ui-muted); }
.config-error { display: flex; flex-direction: column; align-items: flex-start; gap: var(--ui-space-1); margin-top: var(--ui-space-1); }
.config-error__message { color: var(--ui-muted); font-size: var(--ui-text-xs); overflow-wrap: anywhere; }
</style>
