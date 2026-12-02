<script setup lang="ts">
// repositories.edit (DetailPage form): host, path and password of one restic repository over
// useLiveForm. Save sends only the touched fields; an empty value keeps the current one on the
// server, so the password field starts empty and nothing can be cleared.
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter, type RouteLocationRaw } from 'vue-router'
import { calls, live } from '@/api/api'
import { ApiError } from '@/api/runtime'
import type { ResticRepositoryItem, UpdateResticRepositoryPayload } from '@/api/types'
import { useLive, useLiveConnection, useLiveStatus } from '@/api/vue'
import Banner from '@/ui/Banner/Banner.vue'
import Button from '@/ui/Button/Button.vue'
import EmptyState from '@/ui/EmptyState/EmptyState.vue'
import Field from '@/ui/Field/Field.vue'
import Input from '@/ui/Input/Input.vue'
import Page from '@/ui/Page/Page.vue'
import PageHeader from '@/ui/PageHeader/PageHeader.vue'
import Select from '@/ui/Select/Select.vue'
import { toast } from '@/ui/Toast/toast'
import { useAgentAction } from '@/ui/agent/registry'
import DetailForm from '@/ui/blocks/DetailForm/DetailForm.vue'
import { useLiveForm } from '@/ui/blocks/LiveForm/liveForm'
import { compareBy, reason, resticURL } from '../repository'
import { updateRepository } from './actions'
import { messages } from './messages'

/** The route passes its params as props (`props: true`). */
const props = defineProps<{ namespace: string; name: string }>()
const { t } = useI18n({ useScope: 'global', messages })
const router = useRouter()
const connection = useLiveConnection()
const params = () => ({ namespace: props.namespace, name: props.name })
const detailRoute = computed((): RouteLocationRaw => ({ name: 'repository-detail', params: params() }))

const form = useLiveForm({
  target: live.repository,
  params,
  call: calls.updateRepository,
  pick: (item: ResticRepositoryItem): UpdateResticRepositoryPayload => ({ hostRef: item.hostRef ?? '', path: item.path ?? '', resticPassword: '' }),
})
const { item, fields } = form
const notFound = computed(() => form.error.value instanceof ApiError && form.error.value.code === 'not_found')
const status = useLiveStatus()
const stale = computed(() => status.value !== 'open' && item.value !== undefined)

const hosts = useLive(live.hosts, {})
const hostItems = computed(() => [...(hosts.data.value?.items ?? [])].sort(compareBy({ key: 'namespace', direction: 'asc' }, ['name'])))
const hostOptions = computed(() => hostItems.value.map(host => ({ value: host.id, label: `${host.id} (${host.baseUrl})` })))
// The native select shows its placeholder only for null; a legacy repository has no host.
const hostRef = computed({
  get: () => fields.hostRef || null,
  set: (value: string | null) => { fields.hostRef = value ?? '' },
})
const host = computed(() => hostItems.value.find(candidate => candidate.id === fields.hostRef))
const preview = computed(() => (host.value ? resticURL(host.value, fields.path ?? '') : undefined))

async function leave(): Promise<void> {
  await router.push(detailRoute.value)
}
function saved(): void {
  toast({ message: t('repositories.edit.saved', { name: props.name }), variant: 'success' })
  void leave()
}

useAgentAction(updateRepository, patch => connection.value.call(calls.updateRepository, params(), patch as UpdateResticRepositoryPayload))
</script>

<template>
  <Page data-page="repositories.edit" width="content">
    <PageHeader :title="t('repositories.edit.title', { name })" :back="detailRoute" :back-label="t('repositories.edit.back')" />

    <EmptyState v-if="notFound" icon="database" :title="t('repositories.edit.notFound')" :description="t('repositories.edit.notFoundHint')">
      <template #action><Button :to="{ name: 'repositories' }">{{ t('repositories.edit.toList') }}</Button></template>
    </EmptyState>
    <template v-else>
      <Banner v-if="stale" icon="clock">{{ t('ui.stale') }}</Banner>
      <!-- One failure per screen: while the repository read fails, DetailForm says so with its Retry. -->
      <Banner v-if="hosts.error.value && !form.error.value" variant="danger">
        {{ t('repositories.edit.hostsFailed') }} {{ reason(hosts.error.value) }}
        <template #action><Button size="sm" @click="hosts.retry()">{{ t('ui.retry') }}</Button></template>
      </Banner>
      <DetailForm :form="form" :title="t('repositories.edit.card')" action="updateRepository" @saved="saved" @cancelled="leave">
        <template #default="{ errors, disabled }">
          <Banner v-if="item && !item.hostRef" variant="warning">{{ t('repositories.edit.legacy') }}</Banner>
          <p class="note">{{ t('repositories.edit.keep') }}</p>
          <Field :label="t('repositories.edit.fields.host')" :error="errors['hostRef']">
            <Select v-model="hostRef" name="hostRef" :options="hostOptions" :placeholder="t('repositories.edit.fields.hostPlaceholder')" :disabled="disabled" />
          </Field>
          <Field :label="t('repositories.edit.fields.path')" :error="errors['path']" :hint="preview ? t('repositories.edit.fields.url', { url: preview }) : undefined">
            <Input v-model="fields.path" name="path" autocomplete="off" :disabled="disabled" />
          </Field>
          <Field :label="t('repositories.edit.fields.resticPassword')" :hint="t('repositories.edit.fields.resticPasswordHint')" :error="errors['resticPassword']">
            <Input v-model="fields.resticPassword" type="password" name="resticPassword" autocomplete="new-password" :disabled="disabled" />
          </Field>
        </template>
      </DetailForm>
    </template>
  </Page>
</template>

<style scoped>
.note { color: var(--ui-muted); font-size: var(--ui-text-sm); }
</style>
