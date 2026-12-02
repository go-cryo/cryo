<script setup lang="ts">
// repositories.snapshot: a DESIGN.md exception (no recipe browses a tree). One folder of a restic
// snapshot per screen, the folder in the URL (?path=), the breadcrumb in the header. The listing
// is a REST read that runs restic ls; a snapshot never changes, so it is not live and never stale.
// The repository record is live, for its initialization state only.
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, type RouteLocationRaw } from 'vue-router'
import { live, reads } from '@/api/api'
import type { SnapshotEntryItem } from '@/api/types'
import { useLive, useLivePair } from '@/api/vue'
import Banner from '@/ui/Banner/Banner.vue'
import Button from '@/ui/Button/Button.vue'
import EmptyState from '@/ui/EmptyState/EmptyState.vue'
import Icon from '@/ui/Icon/Icon.vue'
import Input from '@/ui/Input/Input.vue'
import Page from '@/ui/Page/Page.vue'
import PageHeader from '@/ui/PageHeader/PageHeader.vue'
import Table, { type TableColumn, type TableSort } from '@/ui/Table/Table.vue'
import { formatAge, formatBytes, formatDateTime } from '@/ui/format'
import { compareBy, matchesSearch, pathSegments, reason, resticFailure, useOnDemand } from '../repository'
import { messages } from './messages'

/** The route passes its params as props (`props: true`). */
const props = defineProps<{ namespace: string; name: string; snapshotId: string }>()
const { t, locale } = useI18n({ useScope: 'global', messages })
const route = useRoute()
const pair = useLivePair()
const repositoryRoute = computed((): RouteLocationRaw => ({ name: 'repository-detail', params: { namespace: props.namespace, name: props.name } }))

const path = computed(() => (typeof route.query['path'] === 'string' && route.query['path'] !== '' ? route.query['path'] : '/'))
const segments = computed(() => pathSegments(path.value))
const folder = (to: string): RouteLocationRaw => ({ query: to === '/' ? {} : { path: to } })

const listing = useOnDemand(signal => pair.value.client.read(reads.snapshotEntries, { namespace: props.namespace, name: props.name, snapshotId: props.snapshotId, path: path.value }, { signal }))
const search = ref('')
watch([path, () => props.snapshotId], () => {
  search.value = ''
  void listing.run()
}, { immediate: true })

const loading = computed(() => listing.running.value)
// Only for the initialization state: a failed read means a failed initialization while the repository says so
const repository = useLive(live.repository, () => ({ namespace: props.namespace, name: props.name }))
const initialization = computed(() => repository.data.value?.initialization)
const failure = computed(() => resticFailure(listing.error.value, initialization.value))
const entries = computed(() => (loading.value ? [] : listing.data.value?.items ?? []))
const sort = ref<TableSort>({ key: 'name', direction: 'asc' })
const isFolder = (entry: SnapshotEntryItem): boolean => entry.type === 'dir'
const rows = computed(() => {
  const compare = compareBy<SnapshotEntryItem>(sort.value, ['name'])
  // Folders first whatever the sort, as every file manager does.
  return entries.value.filter(entry => matchesSearch({ name: entry.name }, search.value))
    .sort((a, b) => Number(isFolder(b)) - Number(isFolder(a)) || compare(a, b))
})
const columns = computed((): TableColumn[] => [
  { key: 'name', label: t('repositories.snapshot.columns.name'), sortable: true },
  { key: 'size', label: t('repositories.snapshot.columns.size'), sortable: true, align: 'end', width: '8rem' },
  { key: 'mtime', label: t('repositories.snapshot.columns.mtime'), sortable: true, width: '12rem' },
])
</script>

<template>
  <Page data-page="repositories.snapshot">
    <PageHeader :title="t('repositories.snapshot.title', { id: snapshotId.slice(0, 8) })" :subtitle="`${namespace}/${name}`"
      :back="repositoryRoute" :back-label="t('repositories.snapshot.back')">
      <template #tabs>
        <nav :aria-label="t('repositories.snapshot.breadcrumb')">
          <ol class="crumbs">
            <li v-for="(segment, index) in segments" :key="segment.path">
              <span v-if="index === segments.length - 1" aria-current="page" class="current">{{ index === 0 ? t('repositories.snapshot.root') : segment.name }}</span>
              <RouterLink v-else :to="folder(segment.path)">{{ index === 0 ? t('repositories.snapshot.root') : segment.name }}</RouterLink>
            </li>
          </ol>
        </nav>
      </template>
    </PageHeader>

    <EmptyState v-if="failure === 'notFound'" icon="archive" :title="t('repositories.snapshot.notFound')" :description="t('repositories.snapshot.notFoundHint')">
      <template #action><Button :to="repositoryRoute">{{ t('repositories.snapshot.toRepository') }}</Button></template>
    </EmptyState>
    <Banner v-else-if="failure === 'initializing'" icon="clock">
      {{ t('repositories.restic.initializing') }}
      <template #action><Button size="sm" @click="listing.run()">{{ t('ui.retry') }}</Button></template>
    </Banner>
    <Banner v-else-if="failure === 'initializationFailed'" variant="danger">
      {{ t('repositories.snapshot.loadFailed') }} {{ t('repositories.restic.initializationFailed') }} {{ initialization?.lastError }}
      <template v-if="initialization?.nextAttempt">{{ t('repositories.restic.nextAttempt', { age: formatAge(initialization.nextAttempt, locale) }) }}</template>
      <template #action><Button size="sm" @click="listing.run()">{{ t('ui.retry') }}</Button></template>
    </Banner>
    <Banner v-else-if="listing.error.value" variant="danger">
      {{ t('repositories.snapshot.loadFailed') }} {{ failure === 'unreachable' ? t('repositories.restic.unreachable') : reason(listing.error.value) }}
      <template #action><Button size="sm" @click="listing.run()">{{ t('ui.retry') }}</Button></template>
    </Banner>
    <EmptyState v-else-if="!loading && listing.data.value && entries.length === 0" icon="folder"
      :title="t('repositories.snapshot.emptyTitle')" :description="t('repositories.snapshot.emptyDescription')">
      <template v-if="path !== '/'" #action><Button :to="folder(segments[segments.length - 2]?.path ?? '/')">{{ t('repositories.snapshot.up') }}</Button></template>
    </EmptyState>
    <template v-else>
      <Input v-model="search" type="search" name="search" class="search" :aria-label="t('repositories.snapshot.search')" :placeholder="t('repositories.snapshot.search')" :disabled="loading">
        <template #prefix><Icon name="search" /></template>
      </Input>
      <p v-if="loading" class="note" aria-live="polite">{{ t('repositories.snapshot.reading') }}</p>
      <Table v-model:sort="sort" :columns="columns" :rows="rows" row-key="path" :loading="loading" :caption="t('repositories.snapshot.caption', { path })">
        <template #cell-name="{ row }">
          <span class="entry">
            <Icon :name="isFolder(row) ? 'folder' : 'file'" :label="isFolder(row) ? t('repositories.snapshot.folder') : undefined" class="kind" :data-kind="row.type" />
            <RouterLink v-if="isFolder(row)" :to="folder(row.path)" class="folder">{{ row.name }}</RouterLink>
            <span v-else>{{ row.name }}</span>
            <span v-if="row.type === 'symlink'" class="note">{{ t('repositories.snapshot.link') }}</span>
          </span>
        </template>
        <template #cell-size="{ row }">{{ isFolder(row) ? '-' : formatBytes(row.size, locale) }}</template>
        <template #cell-mtime="{ row }">{{ row.mtime ? formatDateTime(row.mtime, locale) : '' }}</template>
        <template #empty>
          <EmptyState :title="t('repositories.snapshot.noMatchTitle')" :description="t('repositories.snapshot.noMatchDescription', { search })">
            <template #action><Button @click="search = ''">{{ t('ui.clearSearch') }}</Button></template>
          </EmptyState>
        </template>
      </Table>
    </template>
  </Page>
</template>

<style scoped>
.crumbs { display: flex; flex-wrap: wrap; align-items: center; gap: var(--ui-space-1); margin: 0; padding: 0; list-style: none; font-size: var(--ui-text-sm); }
.crumbs li { display: inline-flex; align-items: center; gap: var(--ui-space-1); overflow-wrap: anywhere; }
.crumbs li + li::before { content: "/"; color: var(--ui-muted); }
.current { font-weight: var(--ui-weight-medium); }
.search { max-width: 24rem; }
.note { color: var(--ui-muted); font-size: var(--ui-text-sm); }
.entry { display: inline-flex; align-items: center; gap: var(--ui-space-2); min-width: 0; overflow-wrap: anywhere; }
.kind { flex: none; color: var(--ui-muted); }
.kind[data-kind="dir"] { color: var(--ui-accent); }
.folder { font-weight: var(--ui-weight-medium); }
</style>
