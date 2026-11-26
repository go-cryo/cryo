<script setup lang="ts">
// backupjobs.edit (DetailPage form): the job's schedule, repository, type block, retention and
// overrides over useLiveForm, so Save sends only the touched fields and a push from elsewhere
// refills the untouched ones. Name, namespace and type are fixed (the ConfigMap's identity and
// its block); only a GitOps config that names no known type gets a type choice, to repair it.
// YAML that does not parse cannot be edited here: the form is read-only and the banner sends the
// operator to the ConfigMap.
// Saved or cancelled, it goes back to the job.
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter, type RouteLocationRaw } from 'vue-router'
import { live } from '@/api/api'
import { ApiError } from '@/api/runtime'
import { useLiveStatus } from '@/api/vue'
import type { BackupJobType } from '@/api/types'
import Banner from '@/ui/Banner/Banner.vue'
import Button from '@/ui/Button/Button.vue'
import EmptyState from '@/ui/EmptyState/EmptyState.vue'
import Field from '@/ui/Field/Field.vue'
import Page from '@/ui/Page/Page.vue'
import PageHeader from '@/ui/PageHeader/PageHeader.vue'
import RadioGroup from '@/ui/RadioGroup/RadioGroup.vue'
import { toast } from '@/ui/Toast/toast'
import { useAgentAction } from '@/ui/agent/registry'
import DetailForm from '@/ui/blocks/DetailForm/DetailForm.vue'
import { useLiveForm } from '@/ui/blocks/LiveForm/liveForm'
import { jobTypes, knownType } from '../backupjobs'
import BackupJobFields from '../form/BackupJobFields.vue'
import { jobFields, updateCall, type JobFields, type S3Credentials } from '../form/fields'
import { updateBackupJob } from './actions'
import { messages } from './messages'

const props = defineProps<{ namespace: string; name: string }>()
const { t } = useI18n({ useScope: 'global', messages })
const router = useRouter()
const detailRoute = computed((): RouteLocationRaw => ({ name: 'backupjob-detail', params: { namespace: props.namespace, name: props.name } }))

const form = useLiveForm({
  target: live.backupJob,
  params: () => ({ namespace: props.namespace, name: props.name }),
  call: updateCall,
  pick: jobFields,
})
const { item: job, error } = form
const notFound = computed(() => error.value instanceof ApiError && error.value.code === 'not_found')
const status = useLiveStatus()
const stale = computed(() => status.value !== 'open' && job.value !== undefined)
/** The job as saved, for the Remove override buttons. */
const stored = computed(() => (job.value ? jobFields(job.value) : undefined))
/** YAML that does not parse: the form shows what is known read-only, only the ConfigMap can be fixed. */
const unreadable = computed(() => job.value?.configErrorCode === 'unparsable')
/** A readable stored config without a known type: the form offers the type, so a save can repair it. */
const typeMissing = computed(() => job.value !== undefined && !unreadable.value && !knownType(job.value.type))
const typeOptions = jobTypes.map(value => ({ value, label: t(`backupjobs.job.types.${value}`) }))

// A job that names a Secret edits that reference; new keys replace it with <job>-s3-credentials.
const credentials = ref<S3Credentials>('secret')
watch(() => job.value?.id, () => { credentials.value = job.value?.s3?.credentialsSecretRef ? 'secret' : 'keys' }, { immediate: true })

async function saved(): Promise<void> {
  toast({ message: t('backupjobs.edit.saved', { name: props.name }), variant: 'success' })
  await router.push(detailRoute.value)
}

useAgentAction(updateBackupJob, async (params) => {
  Object.assign(form.fields, params as Partial<JobFields>)
  if (await form.save()) await saved()
})
</script>

<template>
  <Page data-page="backupjobs.edit" width="content">
    <PageHeader :title="t('backupjobs.edit.title', { name })" :subtitle="job && knownType(job.type) ? t('backupjobs.edit.subtitle', { namespace, type: t(`backupjobs.job.types.${job.type}`) }) : namespace"
      :back="detailRoute" :back-label="t('backupjobs.edit.back')" />

    <EmptyState v-if="notFound" icon="archive" :title="t('backupjobs.edit.notFound')" :description="t('backupjobs.edit.notFoundHint')">
      <template #action><Button :to="{ name: 'backupjobs' }">{{ t('backupjobs.edit.toList') }}</Button></template>
    </EmptyState>
    <template v-else>
      <Banner v-if="stale" icon="clock">{{ t('ui.stale') }}</Banner>
      <Banner v-if="job?.configError" variant="danger" data-config-error>
        {{ unreadable ? t('backupjobs.edit.unreadableConfig') : t('backupjobs.edit.invalidConfig') }}
        <pre class="config-error">{{ job.configError }}</pre>
      </Banner>
      <DetailForm :form="form" :title="t('backupjobs.edit.card')" action="updateBackupJob" :readonly="unreadable" @saved="saved" @cancelled="router.push(detailRoute)">
        <template #default="{ fields, errors, disabled }">
          <BackupJobFields v-if="job" v-model:credentials="credentials" :fields="fields" :type="fields.type" :errors="errors" :disabled="disabled" :stored="stored" editing>
            <template v-if="typeMissing" #identity>
              <Field :label="t('backupjobs.job.fields.type')" :hint="t('backupjobs.edit.typeHint')" :error="errors['type']" group required>
                <RadioGroup :model-value="knownType(fields.type) ? fields.type : null" name="type" :options="typeOptions" :disabled="disabled"
                  @update:model-value="value => (fields.type = value as BackupJobType)" />
              </Field>
            </template>
          </BackupJobFields>
        </template>
      </DetailForm>
    </template>
  </Page>
</template>

<style scoped>
.config-error { margin: var(--ui-space-2) 0 0; font-size: var(--ui-text-xs); white-space: pre-wrap; overflow-wrap: anywhere; }
</style>
