<script setup lang="ts">
// hosts.detail (DetailPage recipe, edit on its own route): one repository host, the repositories
// on it, Edit and Delete. deleteHost answers 409 without the referencing repositories (livewire's
// Conflict carries no fields), so the page derives them from the live repositories list, before
// the delete (the dialog says why it is blocked) and after a 409 (a repository created meanwhile).
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter, type RouteLocationRaw } from 'vue-router'
import { calls, live } from '@/api/api'
import { ApiError } from '@/api/runtime'
import type { ResticRepositoryItem } from '@/api/types'
import { useLive, useLiveConnection } from '@/api/vue'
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
import Table, { type TableColumn } from '@/ui/Table/Table.vue'
import { toast } from '@/ui/Toast/toast'
import { useAgentAction } from '@/ui/agent/registry'
import { deleteHost } from './actions'
import { messages } from './messages'
import { reason } from '../../repositories/repository'

/** The route passes its params as props (`props: true`). */
const props = defineProps<{ namespace: string; name: string }>()
const { t } = useI18n({ useScope: 'global', messages })
const router = useRouter()
const connection = useLiveConnection()
const listRoute: RouteLocationRaw = { name: 'hosts' }
const id = computed(() => `${props.namespace}/${props.name}`)

const host = useLive(live.host, () => ({ namespace: props.namespace, name: props.name }))
const notFound = computed(() => host.error.value instanceof ApiError && host.error.value.code === 'not_found')
const refusal = computed(() => {
  const error = host.error.value
  if (error instanceof ApiError && error.code === 'forbidden') return t('ui.forbidden')
  return error ? `${t('hosts.detail.loadFailed')} ${reason(error)}` : undefined
})
const stale = computed(() => host.stale.value && host.data.value !== undefined)

const repositories = useLive(live.repositories)
const referencing = computed(() => (repositories.data.value?.items ?? []).filter(repository => repository.hostRef === id.value))
const repositoryColumns = computed((): TableColumn[] => [
  { key: 'name', label: t('hosts.fields.name') },
  { key: 'namespace', label: t('hosts.fields.namespace') },
  { key: 'path', label: t('hosts.detail.path'), hideOnPhone: true },
])
const repositoryRoute = (repository: ResticRepositoryItem): RouteLocationRaw => ({ name: 'repository-detail', params: { namespace: repository.namespace, name: repository.name } })
const openRepository = (repository: ResticRepositoryItem) => router.push(repositoryRoute(repository))

const confirming = ref(false)
const deleting = ref(false)
/** The server refused the delete with 409: a repository references the host, listed or not. */
const conflict = ref(false)
const blocked = computed(() => referencing.value.length > 0 || conflict.value)

function ask(): void {
  conflict.value = false
  confirming.value = true
}

async function remove(): Promise<void> {
  deleting.value = true
  try {
    await connection.value.call(calls.deleteHost, { namespace: props.namespace, name: props.name }, undefined)
    toast({ message: t('hosts.detail.deleted', { name: props.name }), variant: 'success' })
    confirming.value = false
    await router.push(listRoute)
  } catch (failure) {
    if (failure instanceof ApiError && failure.code === 'conflict') conflict.value = true
    else toast({ message: `${t('hosts.detail.deleteFailed', { name: props.name })} ${reason(failure as Error)}`, variant: 'danger' })
  } finally {
    deleting.value = false
  }
}

useAgentAction(deleteHost, () => remove())
</script>

<template>
  <Page data-page="hosts.detail">
    <PageHeader :title="host.data.value?.name ?? name" :subtitle="namespace" :back="listRoute" :back-label="t('hosts.detail.back')">
      <template v-if="host.data.value" #actions>
        <Button data-action="deleteHost" @click="ask">
          <template #icon><Icon name="trash" /></template>{{ t('hosts.detail.delete') }}
        </Button>
        <Button :to="{ name: 'host-edit', params: { namespace, name } }">
          <template #icon><Icon name="pencil" /></template>{{ t('hosts.detail.edit') }}
        </Button>
      </template>
    </PageHeader>

    <EmptyState v-if="notFound" icon="server" :title="t('hosts.detail.notFound')" :description="t('hosts.detail.notFoundHint')">
      <template #action><Button :to="listRoute">{{ t('hosts.detail.back') }}</Button></template>
    </EmptyState>
    <Banner v-else-if="host.error.value" variant="danger">
      {{ refusal }}
      <template #action><Button size="sm" @click="host.retry()">{{ t('ui.retry') }}</Button></template>
    </Banner>
    <template v-else>
      <Banner v-if="stale" icon="clock">{{ t('ui.stale') }}</Banner>
      <Card :title="t('hosts.detail.details')" as="section">
        <Facts :aria-busy="host.loading.value || undefined">
          <dt>{{ t('hosts.fields.type') }}</dt>
          <dd>
            <Badge v-if="host.data.value">{{ t(`hosts.types.${host.data.value.type}`) }}</Badge>
            <Skeleton v-else width="5rem" />
          </dd>
          <dt>{{ t('hosts.fields.baseUrl') }}</dt>
          <dd>
            <code v-if="host.data.value" class="url">{{ host.data.value.baseUrl }}</code>
            <Skeleton v-else width="16rem" />
          </dd>
          <dt>{{ t('hosts.fields.namespace') }}</dt>
          <dd>{{ namespace }}</dd>
        </Facts>
      </Card>
      <Card v-if="host.data.value" :title="t('hosts.detail.repositories')" as="section" :flush="referencing.length > 0">
        <template #actions>
          <Button variant="ghost" size="sm" :to="{ name: 'repository-add', query: { hostRef: id } }">
            <template #icon><Icon name="plus" /></template>{{ t('hosts.detail.addRepository') }}
          </Button>
        </template>
        <Banner v-if="repositories.error.value" variant="danger">
          {{ t('hosts.detail.repositoriesFailed') }}
          <template #action><Button size="sm" @click="repositories.retry()">{{ t('ui.retry') }}</Button></template>
        </Banner>
        <p v-else-if="repositories.data.value && referencing.length === 0" class="muted">{{ t('hosts.detail.repositoriesEmpty') }}</p>
        <Table v-else :columns="repositoryColumns" :rows="referencing" row-key="id" :loading="repositories.loading.value" :loading-rows="2"
          :caption="t('hosts.detail.repositories')" frameless @row-click="openRepository">
          <template #cell-name="{ row }"><RouterLink :to="repositoryRoute(row)">{{ row.name }}</RouterLink></template>
          <template #cell-path="{ row }"><code>{{ row.path }}</code></template>
        </Table>
      </Card>
    </template>

    <Dialog v-model="confirming" variant="danger" size="sm" :persistent="deleting"
      :title="blocked ? t('hosts.detail.blockedTitle', { name }) : t('hosts.detail.deleteTitle', { name })"
      :description="blocked ? undefined : t('hosts.detail.deleteDescription', { id })">
      <!-- A slot only while blocked: an empty default slot would still draw the dialog's body. -->
      <template v-if="blocked" #default>
        <div class="blocked">
          <p>{{ referencing.length > 0 ? t('hosts.detail.blockedDescription', referencing.length) : t('hosts.detail.blockedUnlisted') }}</p>
          <ul v-if="referencing.length > 0">
            <li v-for="repository in referencing" :key="repository.id">
              <RouterLink :to="repositoryRoute(repository)"><code>{{ repository.id }}</code></RouterLink>
            </li>
          </ul>
        </div>
      </template>
      <template #actions>
        <Button v-if="blocked" @click="confirming = false">{{ t('ui.close') }}</Button>
        <template v-else>
          <Button :disabled="deleting" @click="confirming = false">{{ t('ui.cancel') }}</Button>
          <Button variant="danger" data-action="deleteHost" :loading="deleting" @click="remove">{{ t('hosts.detail.deleteConfirm') }}</Button>
        </template>
      </template>
    </Dialog>
  </Page>
</template>

<style scoped>
.url { overflow-wrap: anywhere; }
.muted { color: var(--ui-muted); }
.blocked { display: flex; flex-direction: column; gap: var(--ui-space-3); }
.blocked ul { display: flex; flex-direction: column; gap: var(--ui-space-1); padding-inline-start: var(--ui-space-5); list-style: disc; }
</style>
