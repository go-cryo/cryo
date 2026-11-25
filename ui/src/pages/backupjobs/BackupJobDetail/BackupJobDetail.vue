<script setup lang="ts">
// backupjobs.detail (DetailPage): one backup job. The header runs it now, edits or deletes it; two
// cards show its configuration and the block of its type; the runs table follows the job's
// worker Jobs live (a triggered run appears and moves to its outcome by push). A run opens in a
// Sheet with its error. One failure, one retry: a refused job read replaces the body.
import { computed, onScopeDispose, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter, type RouteLocationRaw } from 'vue-router'
import { calls, live } from '@/api/api'
import { ApiError } from '@/api/runtime'
import type { BackupRunItem } from '@/api/types'
import { useLive, useLiveConnection, useLiveStatus } from '@/api/vue'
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
import Sheet from '@/ui/Sheet/Sheet.vue'
import Skeleton from '@/ui/Skeleton/Skeleton.vue'
import Table, { type TableColumn } from '@/ui/Table/Table.vue'
import { toast } from '@/ui/Toast/toast'
import { useAgentAction } from '@/ui/agent/registry'
import { formatAge, formatDateTime, formatSpan } from '@/ui/format'
import { knownType, newestFirst, repositoryRoute, retentionText, runDuration, runTone } from '../backupjobs'
import { deleteBackupJob, triggerBackupJob } from './actions'
import { messages } from './messages'
import { reason } from '../../repositories/repository'

const props = defineProps<{ namespace: string; name: string }>()
const { t, locale } = useI18n({ useScope: 'global', messages })
const router = useRouter()
const connection = useLiveConnection()
const listRoute: RouteLocationRaw = { name: 'backupjobs' }
const params = (): { namespace: string; name: string } => ({ namespace: props.namespace, name: props.name })

const read = useLive(live.backupJob, params)
const job = read.data
const notFound = computed(() => read.error.value instanceof ApiError && read.error.value.code === 'not_found')
const refusal = computed(() => {
  const error = read.error.value
  if (error instanceof ApiError && error.code === 'forbidden') return t('ui.forbidden')
  return error ? `${t('backupjobs.detail.loadFailed')} ${reason(error)}` : undefined
})
const status = useLiveStatus()
const stale = computed(() => status.value !== 'open' && job.value !== undefined)
const f = (key: string): string => t(`backupjobs.job.fields.${key}`)

// Running durations and "in 3 hours" move with the clock.
const now = ref(new Date())
const tick = setInterval(() => (now.value = new Date()), 5_000)
onScopeDispose(() => clearInterval(tick))

const repository = computed(() => (job.value ? repositoryRoute(job.value.repositoryRef) : undefined))
const retention = computed(() => (job.value ? retentionText(job.value, t) : ''))
/** Another job a warning names, `namespace/name`, as its detail page. */
const otherJob = (id: string): RouteLocationRaw => { const [namespace = '', name = ''] = id.split('/'); return { name: 'backupjob-detail', params: { namespace, name } } }

/** The type block as label/value rows; empty values say what applies instead. */
const source = computed((): [string, string][] => {
  const value = job.value
  const otherwise = (text: string | number | undefined, fallback: string): string => (text === undefined || text === '' || text === 0 ? fallback : String(text))
  const staging = (block: { stagingVolume?: string; stagingSize?: string; stagingStorageClassName?: string }): [string, string][] => [
    [f('stagingVolume'), t(`backupjobs.job.staging.${block.stagingVolume === 'emptyDir' ? 'emptyDir' : 'pvc'}`)],
    [block.stagingVolume === 'emptyDir' ? f('stagingSizeLimit') : f('stagingSize'), otherwise(block.stagingSize, '1Gi')],
    ...(block.stagingVolume === 'emptyDir' && !block.stagingStorageClassName ? [] : [[f('stagingStorageClassName'), otherwise(block.stagingStorageClassName, t('backupjobs.detail.fromSettings'))] as [string, string]]),
  ]
  if (value?.psql) {
    const block = value.psql
    return [[f('hostname'), `${block.hostname}:${block.port ?? 5432}`], [f('database'), block.database], [f('username'), block.username],
      [f('credentialSecretRef'), otherwise(block.credentialSecretRef, t('backupjobs.job.none'))], ...staging(block)]
  }
  if (value?.s3) {
    const block = value.s3
    const secret = block.credentialsSecretRef
    return [[f('endpoint'), block.endpoint], [f('bucket'), block.bucket],
      [f('credentialsSecretRef'), secret ? `${secret.name} (${secret.accessKeyKey}, ${secret.secretKeyKey})` : t('backupjobs.job.none')], ...staging(block)]
  }
  if (value?.pvc) {
    const block = value.pvc
    return [[f('claimName'), block.claimName], [f('volumeSnapshotClassName'), otherwise(block.volumeSnapshotClassName, t('backupjobs.job.defaultValue'))],
      [f('snapshotRetention'), otherwise(block.snapshotRetention, t('backupjobs.detail.allKept'))],
      [f('stagingStorageClassName'), otherwise(block.stagingStorageClassName, t('backupjobs.detail.sourceClass'))],
      [f('stagingAccessMode'), otherwise(block.stagingAccessMode, 'ReadWriteOnce')]]
  }
  return []
})

// The runs: the job's worker Jobs that still exist, newest first.
const runsRead = useLive(live.backupRuns, params)
const runs = computed(() => newestFirst(runsRead.data.value?.items ?? []))
// A run pushed between two ticks (a triggered one, the pvc run before its worker Job exists) starts
// after the last tick: move the clock with it, or its age and duration wait for the next tick.
watch(() => runsRead.data.value, () => (now.value = new Date()))
const runsLoading = computed(() => !runsRead.error.value && runsRead.loading.value)
const runColumns = computed((): TableColumn[] => [
  { key: 'status', label: t('backupjobs.detail.runs.status'), width: '9rem' },
  { key: 'startTime', label: t('backupjobs.detail.runs.started') },
  { key: 'duration', label: t('backupjobs.detail.runs.duration'), align: 'end', width: '7rem' },
  { key: 'name', label: t('backupjobs.detail.runs.name'), hideOnPhone: true },
])
const openRun = ref<string>()
const shownRun = computed((): BackupRunItem | undefined => runs.value.find(run => run.id === openRun.value))
const sheetOpen = computed({ get: () => shownRun.value !== undefined, set: open => { if (!open) openRun.value = undefined } })

const triggering = ref(false)
async function trigger(): Promise<void> {
  triggering.value = true
  try {
    const run = await connection.value.call(calls.triggerBackupJob, params(), undefined)
    toast({ message: t('backupjobs.detail.started', { run: run.name }), variant: 'success' })
  } catch (failure) {
    // 409 in_progress: one run per backup job at a time, and one is going on
    const message = failure instanceof ApiError && failure.code === 'in_progress'
      ? t('backupjobs.detail.alreadyRunning')
      : `${t('backupjobs.detail.triggerFailed')} ${reason(failure as Error)}`
    toast({ message, variant: 'danger' })
  } finally {
    triggering.value = false
  }
}

const confirming = ref(false)
const deleting = ref(false)
async function remove(): Promise<void> {
  deleting.value = true
  try {
    await connection.value.call(calls.deleteBackupJob, params(), undefined)
    toast({ message: t('backupjobs.detail.deleted', { name: props.name }), variant: 'success' })
    confirming.value = false
    await router.push(listRoute)
  } catch (failure) {
    toast({ message: `${t('backupjobs.detail.deleteFailed', { name: props.name })} ${reason(failure as Error)}`, variant: 'danger' })
  } finally {
    deleting.value = false
  }
}

useAgentAction(triggerBackupJob, () => trigger())
useAgentAction(deleteBackupJob, () => remove())
</script>

<template>
  <Page data-page="backupjobs.detail">
    <PageHeader :title="name" :back="listRoute" :back-label="t('backupjobs.detail.back')">
      <template #subtitle>
        <span class="subtitle">
          <Badge v-if="knownType(job?.type)">{{ t(`backupjobs.job.types.${job?.type}`) }}</Badge>
          <Badge v-if="job?.configError" variant="danger" dot data-config-error>{{ t('backupjobs.job.invalidConfig') }}</Badge>
          <Badge v-for="warning in job?.warnings ?? []" :key="warning.code" variant="warning" dot :data-warning="warning.code">{{ t(`backupjobs.job.warnings.${warning.code}`, t('backupjobs.job.warnings.other')) }}</Badge>
          <Badge v-if="job?.suspend" variant="warning" dot>{{ t('backupjobs.job.suspended') }}</Badge>
          <span>{{ namespace }}</span>
        </span>
      </template>
      <template v-if="job" #actions>
        <Button data-action="deleteBackupJob" @click="confirming = true">
          <template #icon><Icon name="trash" /></template>{{ t('backupjobs.detail.delete') }}
        </Button>
        <Button :to="{ name: 'backupjob-edit', params: { namespace, name } }">
          <template #icon><Icon name="pencil" /></template>{{ t('backupjobs.detail.edit') }}
        </Button>
        <Button variant="primary" data-action="triggerBackupJob" :loading="triggering" :disabled="!!job.configError"
          :aria-describedby="job.configError ? 'backupjob-config-error' : undefined" @click="trigger">
          <template #icon><Icon name="play" /></template>{{ t('backupjobs.detail.runNow') }}
        </Button>
      </template>
    </PageHeader>

    <EmptyState v-if="notFound" icon="archive" :title="t('backupjobs.detail.notFound')" :description="t('backupjobs.detail.notFoundHint')">
      <template #action><Button :to="listRoute">{{ t('backupjobs.detail.back') }}</Button></template>
    </EmptyState>
    <Banner v-else-if="read.error.value" variant="danger">
      {{ refusal }}
      <template #action><Button size="sm" @click="read.retry()">{{ t('ui.retry') }}</Button></template>
    </Banner>
    <div v-else-if="!job" class="columns" aria-busy="true">
      <Card v-for="card in 2" :key="card"><Skeleton v-for="line in 5" :key="line" /></Card>
    </div>
    <template v-else>
      <Banner v-if="stale" icon="clock">{{ t('ui.stale') }}</Banner>
      <Banner v-if="job.configError" id="backupjob-config-error" variant="danger" data-config-error>
        {{ t('backupjobs.detail.invalidConfig') }}
        <pre class="message config-error">{{ job.configError }}</pre>
      </Banner>
      <!-- A warning does not stop the job: it runs, but something about it needs the operator. -->
      <Banner v-for="warning in job.warnings ?? []" :key="warning.code" variant="warning" :data-warning="warning.code">
        <template v-if="warning.code === 'shared_snapshot_group'">
          {{ t('backupjobs.detail.sharedGroup') }}
          <template v-for="(other, index) in warning.jobs ?? []" :key="other"><template v-if="index > 0">, </template><RouterLink :to="otherJob(other)">{{ other }}</RouterLink></template>.
          {{ t('backupjobs.detail.sharedGroupAdvice') }}
        </template>
        <template v-else>{{ warning.message }}</template>
      </Banner>
      <div class="columns">
        <Card :title="t('backupjobs.detail.configuration')" as="section">
          <Facts>
            <dt>{{ f('schedule') }}</dt><dd><code>{{ job.schedule }}</code></dd>
            <dt>{{ f('nextRun') }}</dt>
            <dd>
              <template v-if="job.configError">{{ t('backupjobs.detail.invalidHint') }}</template>
              <template v-else-if="job.suspend">{{ t('backupjobs.detail.suspendedHint') }}</template>
              <template v-else-if="job.nextRun">{{ formatDateTime(job.nextRun, locale) }} ({{ formatAge(job.nextRun, locale, now) }})</template>
              <Badge v-else variant="warning">{{ t('backupjobs.detail.unscheduled') }}</Badge>
            </dd>
            <dt>{{ f('repositoryRef') }}</dt>
            <dd><RouterLink v-if="repository" :to="repository">{{ job.repositoryRef }}</RouterLink><template v-else>{{ job.repositoryRef }}</template></dd>
            <dt>{{ f('retention') }}</dt><dd data-retention>{{ retention }}</dd>
            <dt>{{ f('deadlineSeconds') }}</dt>
            <dd>{{ job.deadlineSeconds ? `${formatSpan(job.deadlineSeconds)} (${t('backupjobs.job.seconds', { n: job.deadlineSeconds })})` : t('backupjobs.detail.fromSettings') }}</dd>
            <dt>{{ f('image') }}</dt><dd>{{ job.image || t('backupjobs.job.defaultValue') }}</dd>
            <dt>{{ t('backupjobs.detail.created') }}</dt><dd>{{ formatDateTime(job.createdAt, locale) }}</dd>
          </Facts>
        </Card>
        <Card v-if="knownType(job.type)" :title="t(`backupjobs.detail.source.${job.type}`)" as="section">
          <Facts>
            <template v-for="[label, value] in source" :key="label"><dt>{{ label }}</dt><dd>{{ value }}</dd></template>
          </Facts>
        </Card>
      </div>

      <Card :title="t('backupjobs.detail.runs.title')" as="section" flush>
        <Banner v-if="runsRead.error.value" variant="danger">
          {{ t('backupjobs.detail.runs.loadFailed') }} {{ reason(runsRead.error.value) }}
          <template #action><Button size="sm" @click="runsRead.retry()">{{ t('ui.retry') }}</Button></template>
        </Banner>
        <Table v-else :columns="runColumns" :rows="runs" row-key="id" :loading="runsLoading" :loading-rows="3" :caption="t('backupjobs.detail.runs.title')" frameless
          @row-click="(run: BackupRunItem) => (openRun = run.id)">
          <template #cell-status="{ row }"><Badge :variant="runTone[row.status]" dot>{{ t(`backupjobs.job.runStatus.${row.status}`) }}</Badge></template>
          <template #cell-startTime="{ row }">
            <time v-if="row.startTime" :datetime="row.startTime" :title="formatDateTime(row.startTime, locale)">{{ formatAge(row.startTime, locale, now) }}</time>
          </template>
          <template #cell-duration="{ row }">{{ runDuration(row, now) }}</template>
          <template #cell-name="{ row }"><code>{{ row.name }}</code></template>
          <template #empty>
            <EmptyState icon="history" :title="t('backupjobs.detail.runs.empty')" :description="t('backupjobs.detail.runs.emptyHint')" />
          </template>
        </Table>
      </Card>
    </template>

    <Sheet v-model="sheetOpen" :title="shownRun?.name ?? ''">
      <Facts v-if="shownRun">
        <dt>{{ t('backupjobs.detail.runs.status') }}</dt>
        <dd><Badge :variant="runTone[shownRun.status]" dot>{{ t(`backupjobs.job.runStatus.${shownRun.status}`) }}</Badge></dd>
        <dt>{{ t('backupjobs.detail.runs.started') }}</dt><dd>{{ shownRun.startTime ? formatDateTime(shownRun.startTime, locale) : '' }}</dd>
        <dt>{{ t('backupjobs.detail.runs.ended') }}</dt><dd>{{ shownRun.endTime ? formatDateTime(shownRun.endTime, locale) : t('backupjobs.detail.runs.notEnded') }}</dd>
        <dt>{{ t('backupjobs.detail.runs.duration') }}</dt><dd>{{ runDuration(shownRun, now) }}</dd>
      </Facts>
      <template v-if="shownRun?.message">
        <h3 class="sheet-heading">{{ t('backupjobs.detail.runs.message') }}</h3>
        <pre class="message">{{ shownRun.message }}</pre>
      </template>
    </Sheet>

    <Dialog v-model="confirming" variant="danger" size="sm" :title="t('backupjobs.detail.deleteTitle', { name })"
      :description="t('backupjobs.detail.deleteDescription')" :persistent="deleting">
      <template #actions>
        <Button :disabled="deleting" @click="confirming = false">{{ t('ui.cancel') }}</Button>
        <Button variant="danger" data-action="deleteBackupJob" :loading="deleting" @click="remove">{{ t('backupjobs.detail.deleteConfirm') }}</Button>
      </template>
    </Dialog>
  </Page>
</template>

<style scoped>
/* Configuration and source side by side, the runs below at full width: a Table under 48rem of its own width turns into cards. */
.columns { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 24rem), 1fr)); gap: var(--ui-space-6); align-items: start; }
.subtitle { display: inline-flex; flex-wrap: wrap; align-items: center; gap: var(--ui-space-2); }
.sheet-heading { margin: var(--ui-space-5) 0 var(--ui-space-2); font-size: var(--ui-text-sm); font-weight: var(--ui-weight-semibold); }
.config-error { margin-top: var(--ui-space-2); background: transparent; padding: 0; }
.message { margin: 0; padding: var(--ui-space-3); background: var(--ui-sunk); border-radius: var(--ui-radius-control); font-size: var(--ui-text-xs); white-space: pre-wrap; overflow-wrap: anywhere; max-height: 60dvh; overflow: auto; }
</style>
