<script setup lang="ts">
// repositories.create (DetailPage form): a restic repository at a path on a host. A local form
// over createRepository; the server's field errors show at the Fields, a name taken shows at the
// name. No local insert: the list and the detail page get the new repository by push.
import { computed, reactive, ref, shallowRef } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter, type RouteLocationRaw } from 'vue-router'
import { calls, live } from '@/api/api'
import { ApiError, prepareCall, type NetworkError, type PreparedCall } from '@/api/runtime'
import type { CreateResticRepositoryPayload } from '@/api/types'
import { useLive, useLiveConnection } from '@/api/vue'
import ActionBar from '@/ui/ActionBar/ActionBar.vue'
import Banner from '@/ui/Banner/Banner.vue'
import Button from '@/ui/Button/Button.vue'
import Card from '@/ui/Card/Card.vue'
import Field from '@/ui/Field/Field.vue'
import Input from '@/ui/Input/Input.vue'
import Page from '@/ui/Page/Page.vue'
import PageHeader from '@/ui/PageHeader/PageHeader.vue'
import Select from '@/ui/Select/Select.vue'
import Skeleton from '@/ui/Skeleton/Skeleton.vue'
import { toast } from '@/ui/Toast/toast'
import { useAgentAction } from '@/ui/agent/registry'
import { useLeaveGuard } from '@/ui/blocks/LiveForm/leaveGuard'
import { compareBy, reason, resticURL } from '../repository'
import { createRepository } from './actions'
import { messages } from './messages'

const { t } = useI18n({ useScope: 'global', messages })
const route = useRoute()
const router = useRouter()
const connection = useLiveConnection()
const listRoute: RouteLocationRaw = { name: 'repositories' }
/** A Kubernetes object name (DNS subdomain), checked by the browser before the server refuses it. */
const kubernetesName = '[a-z0-9]([\\-a-z0-9]*[a-z0-9])?(\\.[a-z0-9]([\\-a-z0-9]*[a-z0-9])?)*'

const hosts = useLive(live.hosts, {})
const hostItems = computed(() => [...(hosts.data.value?.items ?? [])].sort(compareBy({ key: 'namespace', direction: 'asc' }, ['name'])))
const hostOptions = computed(() => hostItems.value.map(host => ({ value: host.id, label: `${host.id} (${host.baseUrl})` })))

const fields = reactive({ name: '', namespace: '', hostRef: '', path: '', resticPassword: '' })
// A link from a host's page may name the host; a single host is the only choice anyway.
const linked = route.query['hostRef']
if (typeof linked === 'string') fields.hostRef = linked
const hostRef = computed({
  get: () => fields.hostRef || (hostItems.value.length === 1 ? hostItems.value[0]!.id : null),
  set: (value: string | null) => { fields.hostRef = value ?? '' },
})
const host = computed(() => hostItems.value.find(item => item.id === hostRef.value))
const preview = computed(() => (host.value && fields.path ? resticURL(host.value, fields.path) : undefined))

const errors = reactive<Record<string, string>>({})
const saveError = shallowRef<ApiError | NetworkError>()
const saving = ref(false)
const saved = ref(false)
const dirty = computed(() => !saved.value && Object.values(fields).some(value => value !== ''))
useLeaveGuard(dirty)
/** The body on its way or failed, so a retry of the same body keeps its Idempotency-Key. */
let prepared: { key: string; call: PreparedCall<CreateResticRepositoryPayload> } | undefined

async function submit(): Promise<void> {
  const body: CreateResticRepositoryPayload = { name: fields.name.trim(), hostRef: hostRef.value ?? '', path: fields.path.trim(), resticPassword: fields.resticPassword }
  if (fields.namespace.trim()) body.namespace = fields.namespace.trim()
  const key = JSON.stringify(body)
  prepared = prepared?.key === key ? prepared : { key, call: prepareCall(calls.createRepository, body) }
  for (const name of Object.keys(errors)) delete errors[name]
  saveError.value = undefined
  saving.value = true
  try {
    const created = await connection.value.call(calls.createRepository, {}, prepared.call.body, { idempotencyKey: prepared.call.idempotencyKey })
    saved.value = true
    toast({ message: t('repositories.create.created', { name: created.name }), variant: 'success' })
    await router.push({ name: 'repository-detail', params: { namespace: created.namespace, name: created.name } })
  } catch (failure) {
    prepared = failure instanceof ApiError ? undefined : prepared
    if (failure instanceof ApiError && failure.code === 'conflict') errors['name'] = t('repositories.create.conflict')
    else if (failure instanceof ApiError && Object.keys(failure.fields).length > 0) Object.assign(errors, failure.fields)
    else saveError.value = failure as ApiError | NetworkError
    await focusInvalid()
  } finally {
    saving.value = false
  }
}

const form = ref<HTMLFormElement>()
async function focusInvalid(): Promise<void> {
  await new Promise(requestAnimationFrame)
  form.value?.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus()
}

useAgentAction(createRepository, async params => {
  Object.assign(fields, params)
  await submit()
})
</script>

<template>
  <Page data-page="repositories.create" width="content">
    <PageHeader :title="t('repositories.create.title')" :back="listRoute" :back-label="t('repositories.create.back')" />

    <Banner v-if="hosts.error.value" variant="danger">
      {{ t('repositories.create.hostsFailed') }} {{ reason(hosts.error.value) }}
      <template #action><Button size="sm" @click="hosts.retry()">{{ t('ui.retry') }}</Button></template>
    </Banner>
    <Banner v-else-if="hosts.data.value && hostItems.length === 0" variant="warning">
      {{ t('repositories.create.noHosts') }}
      <template #action><Button size="sm" :to="{ name: 'host-add' }">{{ t('repositories.create.addHost') }}</Button></template>
    </Banner>

    <form ref="form" class="form" @submit.prevent="submit">
      <Card :title="t('repositories.create.card')" as="section">
        <div class="fields">
          <Field :label="t('repositories.create.fields.name')" :hint="t('repositories.create.fields.nameHint')" :error="errors['name']" required>
            <Input v-model="fields.name" name="name" autocomplete="off" :pattern="kubernetesName" :disabled="saving" />
          </Field>
          <Field :label="t('repositories.create.fields.namespace')" :hint="t('repositories.create.fields.namespaceHint')" :error="errors['namespace']">
            <Input v-model="fields.namespace" name="namespace" autocomplete="off" :disabled="saving" />
          </Field>
          <Field :label="t('repositories.create.fields.host')" :error="errors['hostRef']" required>
            <Skeleton v-if="!hosts.error.value && hosts.loading.value" shape="rect" height="var(--ui-control-h)" />
            <Select v-else v-model="hostRef" name="hostRef" :options="hostOptions" :placeholder="t('repositories.create.fields.hostPlaceholder')" :disabled="saving" />
          </Field>
          <Field :label="t('repositories.create.fields.path')" :error="errors['path']" required
            :hint="preview ? t('repositories.create.fields.url', { url: preview }) : t('repositories.create.fields.pathHint', { example: t(`repositories.create.examples.${host?.type ?? 's3'}`) })">
            <Input v-model="fields.path" name="path" autocomplete="off" :disabled="saving" />
          </Field>
          <Field :label="t('repositories.create.fields.resticPassword')" :hint="t('repositories.create.fields.resticPasswordHint')" :error="errors['resticPassword']" required>
            <Input v-model="fields.resticPassword" type="password" name="resticPassword" autocomplete="new-password" :disabled="saving" />
          </Field>
          <Banner v-if="saveError" variant="danger">{{ reason(saveError) || t('ui.saveFailed') }}</Banner>
        </div>
      </Card>
      <ActionBar>
        <Button :to="listRoute">{{ t('ui.cancel') }}</Button>
        <Button type="submit" variant="primary" data-action="createRepository" :loading="saving">{{ t('repositories.create.submit') }}</Button>
      </ActionBar>
    </form>
  </Page>
</template>

<style scoped>
.form { display: flex; flex-direction: column; gap: var(--ui-space-4); }
.fields { display: flex; flex-direction: column; gap: var(--ui-space-4); }
</style>
