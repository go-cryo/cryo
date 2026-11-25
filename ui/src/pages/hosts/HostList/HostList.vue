<script setup lang="ts">
// hosts.list: the repository hosts, a DESIGN.md exception (closest ListPage): the typed live list
// `hosts` has no server filter, sort or paging, so search and sort run on the client over the
// tens of host Secrets of the namespace.
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { live } from '@/api/api'
import { ApiError } from '@/api/runtime'
import type { HostItem } from '@/api/types'
import { useLive } from '@/api/vue'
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
import { reason } from '../../repositories/repository'

const { t } = useI18n({ useScope: 'global', messages })
const router = useRouter()

const hosts = useLive(live.hosts)
const items = computed(() => hosts.data.value?.items ?? [])
const stale = computed(() => hosts.stale.value && hosts.data.value !== undefined)
const refusal = computed(() => {
  const error = hosts.error.value
  if (error instanceof ApiError && error.code === 'forbidden') return t('ui.forbidden')
  return error ? `${t('hosts.list.loadFailed')} ${reason(error)}` : undefined
})

const search = ref('')
const sort = ref<TableSort>({ key: 'name', direction: 'asc' })
type SortKey = 'name' | 'namespace' | 'type'
const rows = computed(() => {
  const needle = search.value.trim().toLowerCase()
  const key = sort.value.key as SortKey
  const sign = sort.value.direction === 'asc' ? 1 : -1
  return items.value
    .filter(host => needle === '' || [host.name, host.namespace, host.baseUrl].some(value => value.toLowerCase().includes(needle)))
    .sort((a, b) => sign * (a[key].localeCompare(b[key]) || a.id.localeCompare(b.id)))
})

const columns = computed((): TableColumn[] => [
  { key: 'name', label: t('hosts.fields.name'), sortable: true },
  { key: 'namespace', label: t('hosts.fields.namespace'), sortable: true },
  { key: 'type', label: t('hosts.fields.type'), sortable: true, width: '9rem' },
  { key: 'baseUrl', label: t('hosts.fields.baseUrl'), hideOnPhone: true },
])

const detail = (host: HostItem) => ({ name: 'host-detail', params: { namespace: host.namespace, name: host.name } })
const open = (host: HostItem) => router.push(detail(host))
</script>

<template>
  <Page data-page="hosts.list" width="full">
    <PageHeader :title="t('hosts.list.title')" :subtitle="items.length > 0 ? t('hosts.list.count', items.length) : undefined">
      <template #actions>
        <Button variant="primary" :to="{ name: 'host-add' }">
          <template #icon><Icon name="plus" /></template>{{ t('hosts.list.add') }}
        </Button>
      </template>
    </PageHeader>

    <Banner v-if="hosts.error.value" variant="danger">
      {{ refusal }}
      <template #action><Button size="sm" @click="hosts.retry()">{{ t('ui.retry') }}</Button></template>
    </Banner>
    <EmptyState v-else-if="hosts.data.value && items.length === 0" icon="server" :title="t('hosts.list.emptyTitle')" :description="t('hosts.list.emptyText')">
      <template #action>
        <Button :to="{ name: 'host-add' }">
          <template #icon><Icon name="plus" /></template>{{ t('hosts.list.add') }}
        </Button>
      </template>
    </EmptyState>
    <template v-else>
      <Banner v-if="stale" icon="clock">{{ t('ui.stale') }}</Banner>
      <div class="toolbar">
        <Input v-model="search" type="search" name="search" :placeholder="t('hosts.list.search')" :aria-label="t('hosts.list.search')">
          <template #prefix><Icon name="search" /></template>
        </Input>
      </div>
      <Table v-model:sort="sort" :columns="columns" :rows="rows" row-key="id" :loading="hosts.loading.value" :loading-rows="3"
        :caption="t('hosts.list.caption')" @row-click="open">
        <template #cell-name="{ row }"><RouterLink :to="detail(row)" class="name">{{ row.name }}</RouterLink></template>
        <template #cell-type="{ row }"><Badge>{{ t(`hosts.types.${row.type}`) }}</Badge></template>
        <template #cell-baseUrl="{ row }"><code class="url">{{ row.baseUrl }}</code></template>
        <template #empty>
          <EmptyState :title="t('hosts.list.noMatch', { search })">
            <template #action><Button @click="search = ''">{{ t('ui.clearSearch') }}</Button></template>
          </EmptyState>
        </template>
      </Table>
    </template>
  </Page>
</template>

<style scoped>
.toolbar { display: flex; flex-wrap: wrap; gap: var(--ui-space-3); }
.toolbar > * { flex: 0 1 24rem; }
.name { font-weight: var(--ui-weight-medium); }
.url { overflow-wrap: anywhere; }
</style>
