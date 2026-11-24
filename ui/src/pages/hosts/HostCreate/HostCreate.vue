<script setup lang="ts">
// hosts.create (DetailPage recipe, the create form of patterns/building-a-form on its own route):
// a local form, createHost on submit, the server's field errors at the Fields, then the new host.
// No type control: the server reads the type from the base URL, so the form does too and shows
// the S3 credentials only for an s3: URL.
import { computed, ref, shallowRef } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter, type RouteLocationRaw } from 'vue-router'
import { calls } from '@/api/api'
import { ApiError, prepareCall, type PreparedCall } from '@/api/runtime'
import type { CreateHostPayload } from '@/api/types'
import { useLiveConnection } from '@/api/vue'
import ActionBar from '@/ui/ActionBar/ActionBar.vue'
import Badge from '@/ui/Badge/Badge.vue'
import Banner from '@/ui/Banner/Banner.vue'
import Button from '@/ui/Button/Button.vue'
import Card from '@/ui/Card/Card.vue'
import Field from '@/ui/Field/Field.vue'
import Input from '@/ui/Input/Input.vue'
import Page from '@/ui/Page/Page.vue'
import PageHeader from '@/ui/PageHeader/PageHeader.vue'
import { toast } from '@/ui/Toast/toast'
import { useAgentAction } from '@/ui/agent/registry'
import { useLeaveGuard } from '@/ui/blocks/LiveForm/leaveGuard'
import { inferHostType, objectNamePattern } from '../host'
import { createHost } from './actions'
import { messages } from './messages'

const { t } = useI18n({ useScope: 'global', messages })
const router = useRouter()
const connection = useLiveConnection()
const listRoute: RouteLocationRaw = { name: 'hosts' }

const empty = (): Required<CreateHostPayload> => ({ name: '', namespace: '', baseUrl: '', awsAccessKeyId: '', awsSecretAccessKey: '', awsDefaultRegion: '' })
const draft = ref(empty())
const hostType = computed(() => inferHostType(draft.value.baseUrl))
const errors = ref<Record<string, string>>({})
const failure = shallowRef<Error>()
const saving = ref(false)
const exists = computed(() => failure.value instanceof ApiError && failure.value.code === 'conflict')
/** Set once the host exists, so the leave guard lets the page go to it. */
const created = ref(false)
const dirty = computed(() => !created.value && Object.values(draft.value).some(value => value !== ''))
useLeaveGuard(dirty)

/** The body on its way or failed: a retry of the same body keeps its Idempotency-Key. */
let prepared: { key: string; call: PreparedCall<CreateHostPayload> } | undefined

/** The filled fields; the AWS ones only for an S3 URL (hidden fields keep what was typed before the URL changed). */
function body(): CreateHostPayload {
  const s3 = hostType.value === 's3'
  return Object.fromEntries(Object.entries(draft.value).filter(([key, value]) => value !== '' && (s3 || !key.startsWith('aws')))) as unknown as CreateHostPayload
}

async function submit(params?: Record<string, unknown>): Promise<void> {
  if (params) Object.assign(draft.value, params)
  const payload = body()
  const key = JSON.stringify(payload)
  prepared = prepared?.key === key ? prepared : { key, call: prepareCall(calls.createHost, payload) }
  saving.value = true
  errors.value = {}
  failure.value = undefined
  try {
    const host = await connection.value.call(calls.createHost, {}, prepared.call.body, { idempotencyKey: prepared.call.idempotencyKey })
    created.value = true
    toast({ message: t('hosts.create.created', { name: host.name }), variant: 'success' })
    await router.push({ name: 'host-detail', params: { namespace: host.namespace, name: host.name } })
  } catch (error) {
    const fieldErrors = error instanceof ApiError ? error.fields : {}
    errors.value = { ...fieldErrors }
    // A refusal the fields explain shows at those fields only.
    if (Object.keys(fieldErrors).length === 0) failure.value = error as Error
  } finally {
    saving.value = false
  }
}

useAgentAction(createHost, params => submit(params))
</script>

<template>
  <Page data-page="hosts.create" width="content">
    <PageHeader :title="t('hosts.create.title')" :back="listRoute" :back-label="t('hosts.create.back')" />

    <form class="form" @submit.prevent="submit()">
      <Card :title="t('hosts.create.details')" as="section">
        <div class="fields">
          <Field :label="t('hosts.fields.name')" :hint="t('hosts.create.nameHint')" :error="errors['name']" required>
            <Input v-model="draft.name" name="name" :pattern="objectNamePattern" maxlength="253" autocomplete="off" :disabled="saving" />
          </Field>
          <Field :label="t('hosts.fields.namespace')" :hint="t('hosts.create.namespaceHint')" :error="errors['namespace']">
            <Input v-model="draft.namespace" name="namespace" :pattern="objectNamePattern" maxlength="63" autocomplete="off" :disabled="saving" />
          </Field>
          <Field :label="t('hosts.fields.baseUrl')" :hint="t('hosts.baseUrlHint')" :error="errors['baseUrl']" required>
            <Input v-model="draft.baseUrl" name="baseUrl" placeholder="s3:https://s3.example.com" autocomplete="off" spellcheck="false" :disabled="saving" />
          </Field>
          <p v-if="draft.baseUrl !== ''" class="detected" aria-live="polite">
            <Badge>{{ t('hosts.create.detected', { kind: t(`hosts.types.${hostType}`) }) }}</Badge>
          </p>
          <template v-if="hostType === 's3'">
            <h3 class="group">{{ t('hosts.credentials') }}</h3>
            <Field :label="t('hosts.fields.awsAccessKeyId')" :error="errors['awsAccessKeyId']">
              <Input v-model="draft.awsAccessKeyId" name="awsAccessKeyId" autocomplete="off" spellcheck="false" :disabled="saving" />
            </Field>
            <Field :label="t('hosts.fields.awsSecretAccessKey')" :error="errors['awsSecretAccessKey']">
              <Input v-model="draft.awsSecretAccessKey" type="password" name="awsSecretAccessKey" autocomplete="new-password" :disabled="saving" />
            </Field>
            <Field :label="t('hosts.fields.awsDefaultRegion')" :error="errors['awsDefaultRegion']">
              <Input v-model="draft.awsDefaultRegion" name="awsDefaultRegion" :placeholder="t('hosts.create.regionPlaceholder')" autocomplete="off" :disabled="saving" />
            </Field>
          </template>
        </div>
      </Card>
      <Banner v-if="failure" variant="danger">{{ exists ? t('hosts.create.exists', { name: draft.name }) : t('hosts.create.failed', { message: failure.message }) }}</Banner>
      <ActionBar>
        <Button :to="listRoute">{{ t('ui.cancel') }}</Button>
        <Button type="submit" variant="primary" data-action="createHost" :loading="saving">{{ t('hosts.create.submit') }}</Button>
      </ActionBar>
    </form>
  </Page>
</template>

<style scoped>
.form { display: flex; flex-direction: column; gap: var(--ui-space-4); }
.fields { display: flex; flex-direction: column; gap: var(--ui-space-4); }
.detected { margin-top: calc(-1 * var(--ui-space-2)); }
.group { font-size: var(--ui-text-md); font-weight: var(--ui-weight-medium); margin-top: var(--ui-space-2); }
</style>
