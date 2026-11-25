<script setup lang="ts">
// backupjobs.create (DetailPage form, patterns/building-a-form): a new PostgreSQL, S3 or PVC backup
// job. One card: name, namespace and type, then the shared job fields of the chosen type. The
// server validates; its `fields` land on the matching Field, a name taken is shown at the name.
// No local insert: the detail page the create leads to reads the job live. Retention starts as
// the Settings default; editing a job never touches it.
import { computed, nextTick, reactive, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter, type RouteLocationRaw } from 'vue-router'
import { calls, live } from '@/api/api'
import { ApiError, prepareCall, type NetworkError, type PreparedCall } from '@/api/runtime'
import type { BackupJobType, CreateBackupJobPayload } from '@/api/types'
import { useLive, useLiveConnection } from '@/api/vue'
import ActionBar from '@/ui/ActionBar/ActionBar.vue'
import Banner from '@/ui/Banner/Banner.vue'
import Button from '@/ui/Button/Button.vue'
import Card from '@/ui/Card/Card.vue'
import Field from '@/ui/Field/Field.vue'
import Input from '@/ui/Input/Input.vue'
import Page from '@/ui/Page/Page.vue'
import PageHeader from '@/ui/PageHeader/PageHeader.vue'
import RadioGroup from '@/ui/RadioGroup/RadioGroup.vue'
import { toast } from '@/ui/Toast/toast'
import { useAgentAction } from '@/ui/agent/registry'
import { useLeaveGuard } from '@/ui/blocks/LiveForm/leaveGuard'
import BackupJobFields from '../form/BackupJobFields.vue'
import { createPayload, emptyDraft, retentionFields } from '../form/fields'
import { createBackupJob } from './actions'
import { messages } from './messages'

const { t } = useI18n({ useScope: 'global', messages })
const router = useRouter()
const connection = useLiveConnection()
const listRoute: RouteLocationRaw = { name: 'backupjobs' }

const draft = reactive(emptyDraft())
/** The draft as the page offered it (empty, then with the default retention): leaving asks only after an edit. */
const offered = ref(JSON.stringify(draft))
/** Set once the job exists, so the leave guard lets the page go to it. */
const done = ref(false)
useLeaveGuard(computed(() => !done.value && JSON.stringify(draft) !== offered.value))

// Prefill once: a later push of the settings must not overwrite what the user typed meanwhile. A
// failed settings read only leaves the fields empty.
const settings = useLive(live.settings)
const stopPrefill = watch(() => settings.data.value, (value) => {
  if (value === undefined) return
  // Edits typed before the settings answered stay unsaved edits: the baseline moves only for an untouched draft.
  const untouched = JSON.stringify(draft) === offered.value
  Object.assign(draft.retention, retentionFields(value.defaultRetention))
  if (untouched) offered.value = JSON.stringify(draft)
  queueMicrotask(() => stopPrefill())
}, { immediate: true })
const errors = reactive<Record<string, string>>({})
const failure = shallowRef<ApiError | NetworkError>()
const saving = ref(false)
const element = ref<HTMLFormElement>()
/** The body on its way or failed: a retry of the same body keeps its Idempotency-Key, so a lost answer creates no second job. */
let prepared: { key: string; call: PreparedCall<CreateBackupJobPayload> } | undefined

const typeOptions = (['psql', 's3', 'pvc'] as const).map(value => ({
  value,
  label: t(`backupjobs.job.types.${value}`),
  description: t(`backupjobs.create.typeHints.${value}`),
}))

async function create(payload: CreateBackupJobPayload): Promise<boolean> {
  const key = JSON.stringify(payload)
  prepared = prepared?.key === key ? prepared : { key, call: prepareCall(calls.createBackupJob, payload) }
  for (const name of Object.keys(errors)) delete errors[name]
  failure.value = undefined
  saving.value = true
  try {
    const created = await connection.value.call(calls.createBackupJob, {}, prepared.call.body, { idempotencyKey: prepared.call.idempotencyKey })
    prepared = undefined
    done.value = true
    toast({ message: t('backupjobs.create.created', { name: created.name }), variant: 'success' })
    await router.push({ name: 'backupjob-detail', params: { namespace: created.namespace, name: created.name } })
    return true
  } catch (error) {
    if (error instanceof ApiError && error.code === 'conflict') errors['name'] = t('backupjobs.create.nameTaken')
    else if (error instanceof ApiError && Object.keys(error.fields).length > 0) Object.assign(errors, error.fields)
    else failure.value = error as ApiError | NetworkError
    await nextTick()
    element.value?.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus()
    return false
  } finally {
    saving.value = false
  }
}

useAgentAction(createBackupJob, params => create(params as unknown as CreateBackupJobPayload))
</script>

<template>
  <Page data-page="backupjobs.create" width="content">
    <PageHeader :title="t('backupjobs.create.title')" :subtitle="t('backupjobs.create.subtitle')" :back="listRoute" :back-label="t('backupjobs.create.back')" />

    <form ref="element" class="form" @submit.prevent="create(createPayload(draft))">
      <Card :title="t('backupjobs.create.card')" as="section">
        <div class="body">
          <BackupJobFields v-model:credentials="draft.s3Credentials" :fields="draft" :type="draft.type" :errors="errors" :disabled="saving" :editing="false">
            <template #identity>
              <div class="pair">
                <Field :label="t('backupjobs.job.fields.name')" :hint="t('backupjobs.create.nameHint')" :error="errors['name']" required>
                  <Input v-model="draft.name" name="name" autocomplete="off" pattern="[a-z0-9]([\-a-z0-9.]*[a-z0-9])?" :disabled="saving" />
                </Field>
                <Field :label="t('backupjobs.job.fields.namespace')" :hint="t('backupjobs.create.namespaceHint')" :error="errors['namespace']">
                  <Input v-model="draft.namespace" name="namespace" autocomplete="off" :disabled="saving" />
                </Field>
              </div>
              <Field :label="t('backupjobs.job.fields.type')" :error="errors['type']" group>
                <RadioGroup :model-value="draft.type" name="type" :options="typeOptions" :disabled="saving"
                  @update:model-value="value => (draft.type = value as BackupJobType)" />
              </Field>
            </template>
          </BackupJobFields>
          <Banner v-if="failure" variant="danger">{{ failure.name === 'ApiError' ? failure.message : t('ui.saveFailed') }}</Banner>
        </div>
      </Card>
      <ActionBar>
        <Button :to="listRoute">{{ t('ui.cancel') }}</Button>
        <Button type="submit" variant="primary" data-action="createBackupJob" :loading="saving">{{ t('backupjobs.create.submit') }}</Button>
      </ActionBar>
    </form>
  </Page>
</template>

<style scoped>
.form { display: flex; flex-direction: column; gap: var(--ui-space-4); }
.body { display: flex; flex-direction: column; gap: var(--ui-space-5); }
.pair { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 14rem), 1fr)); gap: var(--ui-space-4); }
</style>
