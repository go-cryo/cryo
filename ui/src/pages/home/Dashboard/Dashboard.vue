<!-- govengers/ui Dashboard @ 9fe8ba1 -->
<script setup lang="ts">
// Dashboard recipe (D8, showing-live-data) for cryo's start page: four tiles and the last run of
// every backup job, all from the one live read of the backup jobs (no read of its own). A failed
// last run is the one thing that stands out (DESIGN.md direction 2): those jobs come first.
// lastRun is the job's newest run as the server reports it; the page counts what it says.
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { live } from '@/api/api'
import type { BackupJobItem } from '@/api/types'
import { useLiveList } from '@/api/vue'
import Badge from '@/ui/Badge/Badge.vue'
import Banner from '@/ui/Banner/Banner.vue'
import Button from '@/ui/Button/Button.vue'
import Card from '@/ui/Card/Card.vue'
import EmptyState from '@/ui/EmptyState/EmptyState.vue'
import Page from '@/ui/Page/Page.vue'
import PageHeader from '@/ui/PageHeader/PageHeader.vue'
import Table, { type TableColumn } from '@/ui/Table/Table.vue'
import StatusTile from '@/ui/blocks/StatusTile/StatusTile.vue'
import { formatAge, formatDateTime } from '@/ui/format'
import { knownType, runTone } from '../../backupjobs/backupjobs'
import { messages } from './messages'
import { overview } from './overview'

const { t, locale } = useI18n({ useScope: 'global', messages })

const router = useRouter()
const jobs = useLiveList(live.backupJobs)
const loading = computed(() => !jobs.error.value && jobs.loading.value)
const stale = computed(() => jobs.stale.value && !jobs.loading.value && jobs.error.value === undefined)

const items = computed(() => jobs.items.value)
const empty = computed(() => !loading.value && !jobs.error.value && items.value.length === 0)

// Relative times ("in 12 minutes") move on without a push, and a push measures from its own moment.
const now = ref(new Date())
const clock = setInterval(() => { now.value = new Date() }, 30_000)
onBeforeUnmount(() => clearInterval(clock))
watch(items, () => { now.value = new Date() })
const figures = computed(() => overview(items.value))
const next = computed(() => figures.value.next)
// The tile's second line: the job that runs next, or that none is scheduled; nothing while loading
// or after a failed read, so the tile renders no empty row (a slot is passed only with content).
const nextLine = computed((): string | undefined => {
  if (jobs.error.value || loading.value) return undefined
  return next.value ? `${next.value.namespace}/${next.value.name}` : t('home.dashboard.tiles.none')
})

// The jobs tile's second line: how many have an invalid config, a warning or are suspended.
const jobsLine = computed((): string | undefined => {
  const parts = [
    figures.value.invalid > 0 ? t('home.dashboard.tiles.invalid', { n: figures.value.invalid }) : '',
    figures.value.warned > 0 ? t('home.dashboard.tiles.warned', { n: figures.value.warned }) : '',
    figures.value.suspended > 0 ? t('home.dashboard.tiles.suspended', { n: figures.value.suspended }) : '',
  ].filter(part => part !== '')
  return parts.length > 0 ? parts.join(', ') : undefined
})

// A count shows '-' when the read failed: a 0 would claim nothing failed.
const count = (value: number): number | string => (jobs.error.value ? '-' : value)

const columns = computed<TableColumn[]>(() => [
  { key: 'name', label: t('home.dashboard.table.job') },
  { key: 'type', label: t('home.dashboard.table.type'), hideOnPhone: true },
  { key: 'lastRun', label: t('home.dashboard.table.lastRun') },
  { key: 'when', label: t('home.dashboard.table.when') },
  { key: 'nextRun', label: t('home.dashboard.table.nextRun'), hideOnPhone: true },
])
const runTime = (job: BackupJobItem): string | undefined => job.lastRun?.endTime ?? job.lastRun?.startTime
</script>

<template>
  <Page data-page="home.dashboard">
    <PageHeader :title="t('home.dashboard.title')" :subtitle="t('home.dashboard.subtitle')">
      <template v-if="stale" #actions><Badge variant="warning" dot>{{ t('ui.stale') }}</Badge></template>
    </PageHeader>

    <Banner v-if="jobs.error.value" variant="danger">
      {{ t('home.dashboard.failed') }}
      <template #action><Button size="sm" @click="jobs.retry()">{{ t('ui.retry') }}</Button></template>
    </Banner>

    <div class="dashboard__tiles">
      <StatusTile :label="t('home.dashboard.tiles.jobs')" :value="count(items.length)" :loading="loading" :to="{ name: 'backupjobs' }">
        <template v-if="jobsLine" #default>{{ jobsLine }}</template>
      </StatusTile>
      <StatusTile
        :label="t('home.dashboard.tiles.failing')"
        :value="count(figures.failing)"
        :loading="loading"
        :state="jobs.error.value ? undefined : figures.failing > 0 ? 'danger' : 'ok'"
        :state-label="t('home.dashboard.tiles.failingState')"
      />
      <StatusTile :label="t('home.dashboard.tiles.running')" :value="count(figures.running)" :loading="loading" />
      <StatusTile
        class="dashboard__next"
        :label="t('home.dashboard.tiles.nextRun')"
        :value="next && !jobs.error.value ? formatAge(next.nextRun, locale, now) : '-'"
        :loading="loading"
        :to="next ? { name: 'backupjob-detail', params: { namespace: next.namespace, name: next.name } } : undefined"
      >
        <template v-if="nextLine" #default>{{ nextLine }}</template>
      </StatusTile>
    </div>

    <Card :title="t('home.dashboard.table.title')" as="section" :flush="!empty">
      <template #actions><Button variant="ghost" size="sm" :to="{ name: 'backupjobs' }">{{ t('home.dashboard.table.all') }}</Button></template>
      <!-- No jobs: the card teaches the first step instead of a table head over nothing. -->
      <EmptyState v-if="empty" :title="t('home.dashboard.table.empty')" :description="t('home.dashboard.table.emptyHint')" icon="archive">
        <template #action><Button variant="primary" :to="{ name: 'backupjob-add' }">{{ t('home.dashboard.table.add') }}</Button></template>
      </EmptyState>
      <Table v-else :columns="columns" :rows="figures.rows" row-key="id" :loading="loading" :caption="t('home.dashboard.table.caption')" frameless
        @row-click="(row: BackupJobItem) => router.push({ name: 'backupjob-detail', params: { namespace: row.namespace, name: row.name } })">
        <template #cell-name="{ row }">
          <span>
            <RouterLink :to="{ name: 'backupjob-detail', params: { namespace: row.namespace, name: row.name } }">{{ row.name }}</RouterLink>
            <span class="dashboard__namespace">{{ row.namespace }}</span>
            <Badge v-if="row.configError" variant="danger" dot data-config-error :title="row.configError">{{ t('home.dashboard.table.invalid') }}</Badge>
            <Badge v-for="warning in row.warnings ?? []" :key="warning.code" variant="warning" dot :data-warning="warning.code" :title="warning.message">{{ t(`home.dashboard.warnings.${warning.code}`, t('home.dashboard.warnings.other')) }}</Badge>
          </span>
        </template>
        <template #cell-type="{ row }"><Badge v-if="knownType(row.type)">{{ t(`home.dashboard.type.${row.type}`) }}</Badge></template>
        <template #cell-lastRun="{ row }">
          <Badge v-if="row.lastRun" :variant="runTone[row.lastRun.status]" dot>{{ t(`home.dashboard.status.${row.lastRun.status}`) }}</Badge>
          <span v-else class="dashboard__muted">{{ t('home.dashboard.table.noRun') }}</span>
        </template>
        <template #cell-when="{ row }">
          <time v-if="runTime(row)" :datetime="runTime(row)" :title="formatDateTime(runTime(row)!, locale)">{{ formatAge(runTime(row)!, locale, now) }}</time>
        </template>
        <template #cell-nextRun="{ row }">
          <Badge v-if="row.suspend" variant="warning">{{ t('home.dashboard.table.suspended') }}</Badge>
          <time v-else-if="row.nextRun" :datetime="row.nextRun" :title="formatDateTime(row.nextRun, locale)">{{ formatAge(row.nextRun, locale, now) }}</time>
        </template>
        <!-- Reached only when the read failed: the Banner above says so, the table adds nothing. -->
        <template #empty><span /></template>
      </Table>
    </Card>
  </Page>
</template>

<style scoped>
/* Three counts and the next run, which carries a phrase and gets the wider column. On a phone the
   counts share one row and the next run takes the row below, instead of four tiles stacked. */
.dashboard__tiles { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)) minmax(0, 1.5fr); gap: var(--ui-space-4); }
@media (max-width: 64rem) {
  .dashboard__tiles { grid-template-columns: repeat(3, minmax(0, 1fr)); }
  .dashboard__next { grid-column: 1 / -1; }
}
@media (max-width: 48rem) {
  .dashboard__tiles { --ui-card-p: var(--ui-space-4); gap: var(--ui-space-2); }
}
.dashboard__namespace { display: block; font-size: var(--ui-text-sm); color: var(--ui-muted); }
.dashboard__muted { color: var(--ui-muted); }
</style>
