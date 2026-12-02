<script setup lang="ts">
// repositories.list: a DESIGN.md exception (closest ListPage). The repositories are a typed live
// list of Kubernetes Secrets without server filter, sort or paging, so search and sort run here.
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { live } from '@/api/api'
import type { ResticRepositoryItem } from '@/api/types'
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
import { messages } from './messages'
import { compareBy, matchesSearch, reason, refParams } from '../repository'

const { t } = useI18n({ useScope: 'global', messages })
const router = useRouter()

const repositories = useLive(live.repositories, {})
const status = useLiveStatus()
const items = computed(() => repositories.data.value?.items ?? [])
const loading = computed(() => !repositories.error.value && repositories.loading.value)
const stale = computed(() => status.value !== 'open' && repositories.data.value !== undefined)

const search = ref('')
const sort = ref<TableSort>({ key: 'name', direction: 'asc' })
const rows = computed(() => items.value.filter(item => matchesSearch(item, search.value)).sort(compareBy(sort.value, ['namespace', 'name'])))

const columns = computed((): TableColumn[] => [
  { key: 'name', label: t('repositories.list.columns.name'), sortable: true },
  { key: 'namespace', label: t('repositories.list.columns.namespace'), sortable: true },
  { key: 'type', label: t('repositories.list.columns.type'), sortable: true, width: '7rem' },
  { key: 'hostRef', label: t('repositories.list.columns.host'), sortable: true, hideOnPhone: true },
  { key: 'url', label: t('repositories.list.columns.url'), hideOnPhone: true },
])

const detail = (item: ResticRepositoryItem) => ({ name: 'repository-detail', params: { namespace: item.namespace, name: item.name } })
const hostDetail = (hostRef: string) => ({ name: 'host-detail', params: refParams(hostRef) })
</script>

<template>
  <Page data-page="repositories.list" width="full">
    <PageHeader :title="t('repositories.list.title')" :subtitle="items.length > 0 ? t('repositories.list.count', items.length) : undefined">
      <template #actions>
        <Button variant="primary" :to="{ name: 'repository-add' }" data-action="createRepository">
          <template #icon><Icon name="plus" /></template>{{ t('repositories.list.add') }}
        </Button>
      </template>
    </PageHeader>

    <Banner v-if="repositories.error.value" variant="danger">
      {{ t('repositories.list.loadFailed') }} {{ reason(repositories.error.value) }}
      <template #action><Button size="sm" @click="repositories.retry()">{{ t('ui.retry') }}</Button></template>
    </Banner>
    <template v-else>
      <Banner v-if="stale" icon="clock">{{ t('ui.stale') }}</Banner>
      <EmptyState v-if="!loading && items.length === 0" icon="database" :title="t('repositories.list.emptyTitle')" :description="t('repositories.list.emptyDescription')">
        <template #action>
          <Button :to="{ name: 'repository-add' }"><template #icon><Icon name="plus" /></template>{{ t('repositories.list.add') }}</Button>
        </template>
      </EmptyState>
      <template v-else>
        <Input v-model="search" type="search" name="search" class="search" :aria-label="t('repositories.list.search')" :placeholder="t('repositories.list.searchPlaceholder')">
          <template #prefix><Icon name="search" /></template>
        </Input>
        <Table v-model:sort="sort" :columns="columns" :rows="rows" row-key="id" :loading="loading" :loading-rows="3"
          :caption="t('repositories.list.caption')" @row-click="row => router.push(detail(row))">
          <template #cell-name="{ row }">
            <RouterLink :to="detail(row)" class="name">{{ row.name }}</RouterLink>
            <Badge v-if="row.initialization.state === 'failed'" variant="danger" size="sm" class="state">{{ t('repositories.list.initializationFailed') }}</Badge>
          </template>
          <template #cell-type="{ row }"><Badge>{{ t(`repositories.list.types.${row.type}`) }}</Badge></template>
          <template #cell-hostRef="{ row }">
            <RouterLink v-if="row.hostRef" :to="hostDetail(row.hostRef)">{{ row.hostRef }}</RouterLink>
            <span v-else class="muted">{{ t('repositories.list.legacy') }}</span>
          </template>
          <template #cell-url="{ row }"><code class="url">{{ row.url }}</code></template>
          <template #empty>
            <EmptyState :title="t('repositories.list.noMatch', { search })">
              <template #action><Button @click="search = ''">{{ t('ui.clearSearch') }}</Button></template>
            </EmptyState>
          </template>
        </Table>
      </template>
    </template>
  </Page>
</template>

<style scoped>
.search { max-width: 24rem; }
.name { font-weight: var(--ui-weight-medium); }
.state { margin-inline-start: var(--ui-space-2); }
.muted { color: var(--ui-muted); }
.url { font-size: var(--ui-text-xs); overflow-wrap: anywhere; }
</style>
