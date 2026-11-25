<script setup lang="ts">
// The fields of a backup job, shared by the create and the edit page: schedule and repository,
// the block of the job's type (PostgreSQL, S3, PVC) with its staging settings, retention, and the
// advanced overrides. Every control is named after its API field, so a server `Invalid` lands on
// the matching Field (`errors['psql.stagingVolume']`). The parent owns `fields` and mutates nothing
// else; this component writes into it as the controls change. On the edit page `stored` is the job
// as saved: an override it sets (image, retention, deadline) gets a Remove button that sets the
// field's clear flag; the field then shows empty and disabled until Save or Keep.
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { live } from '@/api/api'
import type { BackupJobType, StagingVolume } from '@/api/types'
import { ApiError } from '@/api/runtime'
import { useLive } from '@/api/vue'
import Banner from '@/ui/Banner/Banner.vue'
import Button from '@/ui/Button/Button.vue'
import Checkbox from '@/ui/Checkbox/Checkbox.vue'
import Field from '@/ui/Field/Field.vue'
import Input from '@/ui/Input/Input.vue'
import RadioGroup from '@/ui/RadioGroup/RadioGroup.vue'
import Select from '@/ui/Select/Select.vue'
import { clearOverride, hasOverride, overrideFlags, type JobFields, type Override, type PostgresFields, type S3Credentials, type S3Fields } from './fields'
import { messages } from './messages'

const props = defineProps<{
  fields: JobFields
  type: BackupJobType
  errors: Record<string, string>
  disabled: boolean
  /** The edit page: write-only and keep-on-empty fields say so. */
  editing: boolean
  /** The edit page: the job as saved, whose overrides can be removed. */
  stored?: JobFields | undefined
}>()

const credentials = defineModel<S3Credentials>('credentials', { required: true })

defineSlots<{ identity?: () => unknown }>()

const { t } = useI18n({ useScope: 'global', messages })
const k = (key: string): string => t(`backupjobs.form.${key}`)
const label = (key: string): string => t(`backupjobs.job.fields.${key}`)

// The repository choice: every repository of the watched namespace, and the stored one even when it is gone.
const repositories = useLive(live.repositories)
const repositoryOptions = computed(() => {
  const ids = (repositories.data.value?.items ?? []).map(repository => repository.id)
  if (props.fields.repositoryRef !== '' && !ids.includes(props.fields.repositoryRef)) ids.push(props.fields.repositoryRef)
  return ids.sort().map(id => ({ value: id, label: id }))
})
const noRepositories = computed(() => repositories.data.value !== undefined && repositoryOptions.value.length === 0)

const stagingOptions = computed(() => (['pvc', 'emptyDir'] as const).map(value => ({ value, label: k(`stagingVolumes.${value}`) })))
const accessModeOptions = computed(() => [
  { value: '', label: k('accessModeDefault') },
  ...['ReadOnlyMany', 'ReadWriteMany', 'ReadWriteOncePod'].map(value => ({ value, label: value })),
])
const credentialOptions = computed(() => (['keys', 'secret'] as const).map(value => ({ value, label: k(`credentials.${value}`), description: k(`credentials.${value}Hint`) })))

const staged = computed((): PostgresFields | S3Fields | undefined => (props.type === 'psql' ? props.fields.psql : props.type === 's3' ? props.fields.s3 : undefined))

// emptyDir has no storage class: a kept value would be refused by the server for a field the form hides.
function setStaging(volume: StagingVolume): void {
  const block = staged.value
  if (!block) return
  block.stagingVolume = volume
  if (volume === 'emptyDir') block.stagingStorageClassName = ''
}

// Naming a Secret needs the whole reference; it starts empty so the three fields can bind.
function setCredentials(choice: S3Credentials): void {
  credentials.value = choice
  const bucket = props.fields.s3
  if (choice === 'secret' && bucket && !bucket.credentialsSecretRef) bucket.credentialsSecretRef = { name: '', accessKeyKey: '', secretKeyKey: '' }
}

const removable = (field: Override): boolean => props.stored !== undefined && hasOverride(props.stored, field)
const cleared = (field: Override): boolean => props.fields[overrideFlags[field]] === true
function remove(field: Override): void {
  if (props.stored) clearOverride(props.fields, props.stored, field)
}
function keep(field: Override): void {
  props.fields[overrideFlags[field]] = false
}
/** The hint of an override: what applies once it is removed, what an empty field does while editing, or the create hint. */
const overrideHint = (field: 'image' | 'deadline', override: Override): string =>
  cleared(override) ? k(`${field}Cleared`) : removable(override) ? k(`${field}Keep`) : k(`${field}Hint`)

const numberOrNull = (value: string | number | null): number | null => (typeof value === 'number' && !Number.isNaN(value) ? value : null)
</script>

<template>
  <fieldset v-if="$slots.identity" class="section">
    <legend class="section__title">{{ k('identity') }}</legend>
    <slot name="identity" />
  </fieldset>

  <fieldset class="section">
    <legend class="section__title">{{ k('schedule') }}</legend>
    <Field :label="label('schedule')" :hint="k('scheduleHint')" :error="errors['schedule']" required>
      <Input v-model="fields.schedule" name="schedule" :placeholder="k('schedulePlaceholder')" autocomplete="off" :disabled="disabled" />
    </Field>
    <Field :label="label('repositoryRef')" :hint="noRepositories ? undefined : k('repositoryHint')" :error="errors['repositoryRef']" required>
      <Select :model-value="fields.repositoryRef || null" name="repositoryRef" :options="repositoryOptions" :placeholder="k('repositoryPlaceholder')" :disabled="disabled"
        @update:model-value="value => (fields.repositoryRef = String(value))" />
    </Field>
    <!-- A failed read of the choices is no refusal of the field: a Banner with Retry, the Select stays valid. -->
    <Banner v-if="repositories.error.value" variant="danger">
      {{ repositories.error.value instanceof ApiError && repositories.error.value.code === 'forbidden' ? t('ui.forbidden') : k('repositoriesFailed') }}
      <template #action><Button size="sm" @click="repositories.retry()">{{ t('ui.retry') }}</Button></template>
    </Banner>
    <p v-if="noRepositories" class="note">
      {{ k('noRepositories') }}
      <Button variant="ghost" size="sm" :to="{ name: 'repository-add' }">{{ k('addRepository') }}</Button>
    </p>
    <Checkbox v-model="fields.suspend" name="suspend" :label="k('suspend')" :description="k('suspendHint')" :disabled="disabled" />
  </fieldset>

  <fieldset v-if="type === 'psql' && fields.psql" class="section">
    <legend class="section__title">{{ k('psql') }}</legend>
    <div class="pair">
      <Field :label="label('hostname')" :error="errors['psql.hostname']" required>
        <Input v-model="fields.psql.hostname" name="psql.hostname" autocomplete="off" :disabled="disabled" />
      </Field>
      <Field :label="label('port')" :hint="k('portHint')" :error="errors['psql.port']">
        <Input :model-value="fields.psql.port" type="number" name="psql.port" :min="1" :max="65535" :disabled="disabled"
          @update:model-value="value => { if (fields.psql) fields.psql.port = numberOrNull(value) }" />
      </Field>
    </div>
    <Field :label="label('database')" :error="errors['psql.database']" required>
      <Input v-model="fields.psql.database" name="psql.database" autocomplete="off" :disabled="disabled" />
    </Field>
    <div class="pair">
      <Field :label="label('username')" :error="errors['psql.username']" required>
        <Input v-model="fields.psql.username" name="psql.username" autocomplete="off" :disabled="disabled" />
      </Field>
      <Field :label="label('password')" :hint="editing ? k('passwordKeep') : k('passwordHint')" :error="errors['psql.password']" :required="!editing">
        <Input v-model="fields.psql.password" type="password" name="psql.password" autocomplete="new-password" :disabled="disabled" />
      </Field>
    </div>
  </fieldset>

  <fieldset v-if="type === 's3' && fields.s3" class="section">
    <legend class="section__title">{{ k('s3') }}</legend>
    <Field :label="label('endpoint')" :hint="k('endpointHint')" :error="errors['s3.endpoint']" required>
      <Input v-model="fields.s3.endpoint" type="url" name="s3.endpoint" autocomplete="off" :disabled="disabled" />
    </Field>
    <Field :label="label('bucket')" :error="errors['s3.bucket']" required>
      <Input v-model="fields.s3.bucket" name="s3.bucket" autocomplete="off" :disabled="disabled" />
    </Field>
    <Field :label="k('credentialsLabel')" group>
      <RadioGroup :model-value="credentials" name="s3Credentials" :options="credentialOptions" :disabled="disabled"
        @update:model-value="value => setCredentials(value as S3Credentials)" />
    </Field>
    <div v-if="credentials === 'keys'" class="pair">
      <Field :label="k('accessKey')" :error="errors['s3.accessKey']" required>
        <Input v-model="fields.s3.accessKey" name="s3.accessKey" autocomplete="off" :disabled="disabled" />
      </Field>
      <Field :label="k('secretKey')" :error="errors['s3.secretKey']" required>
        <Input v-model="fields.s3.secretKey" type="password" name="s3.secretKey" autocomplete="new-password" :disabled="disabled" />
      </Field>
    </div>
    <template v-else-if="fields.s3.credentialsSecretRef">
      <Field :label="k('secretName')" :hint="k('secretNameHint')" :error="errors['s3.credentialsSecretRef.name']" required>
        <Input v-model="fields.s3.credentialsSecretRef.name" name="s3.credentialsSecretRef.name" autocomplete="off" :disabled="disabled" />
      </Field>
      <div class="pair">
        <Field :label="k('accessKeyKey')" :error="errors['s3.credentialsSecretRef.accessKeyKey']" required>
          <Input v-model="fields.s3.credentialsSecretRef.accessKeyKey" name="s3.credentialsSecretRef.accessKeyKey" autocomplete="off" :disabled="disabled" />
        </Field>
        <Field :label="k('secretKeyKey')" :error="errors['s3.credentialsSecretRef.secretKeyKey']" required>
          <Input v-model="fields.s3.credentialsSecretRef.secretKeyKey" name="s3.credentialsSecretRef.secretKeyKey" autocomplete="off" :disabled="disabled" />
        </Field>
      </div>
    </template>
  </fieldset>

  <fieldset v-if="staged" class="section">
    <legend class="section__title">{{ k('staging') }}</legend>
    <Field :label="label('stagingVolume')" :hint="staged.stagingVolume === 'emptyDir' ? k('emptyDirHint') : k('pvcStagingHint')" :error="errors[`${type}.stagingVolume`]">
      <Select :model-value="staged.stagingVolume" :name="`${type}.stagingVolume`" :options="stagingOptions" :disabled="disabled"
        @update:model-value="value => setStaging(value as StagingVolume)" />
    </Field>
    <div class="pair">
      <Field :label="staged.stagingVolume === 'emptyDir' ? label('stagingSizeLimit') : label('stagingSize')" :hint="k('stagingSizeHint')" :error="errors[`${type}.stagingSize`]">
        <Input v-model="staged.stagingSize" :name="`${type}.stagingSize`" autocomplete="off" :disabled="disabled" />
      </Field>
      <Field v-if="staged.stagingVolume !== 'emptyDir'" :label="label('stagingStorageClassName')" :hint="k('storageClassHint')" :error="errors[`${type}.stagingStorageClassName`]">
        <Input v-model="staged.stagingStorageClassName" :name="`${type}.stagingStorageClassName`" autocomplete="off" :disabled="disabled" />
      </Field>
    </div>
  </fieldset>

  <fieldset v-if="type === 'pvc' && fields.pvc" class="section">
    <legend class="section__title">{{ k('pvc') }}</legend>
    <Field :label="label('claimName')" :hint="k('claimNameHint')" :error="errors['pvc.claimName']" required>
      <Input v-model="fields.pvc.claimName" name="pvc.claimName" autocomplete="off" :disabled="disabled" />
    </Field>
    <div class="pair">
      <Field :label="label('volumeSnapshotClassName')" :hint="k('snapshotClassHint')" :error="errors['pvc.volumeSnapshotClassName']">
        <Input v-model="fields.pvc.volumeSnapshotClassName" name="pvc.volumeSnapshotClassName" autocomplete="off" :disabled="disabled" />
      </Field>
      <Field :label="label('snapshotRetention')" :hint="k('snapshotRetentionHint')" :error="errors['pvc.snapshotRetention']">
        <Input :model-value="fields.pvc.snapshotRetention" type="number" name="pvc.snapshotRetention" :min="0" :disabled="disabled"
          @update:model-value="value => { if (fields.pvc) fields.pvc.snapshotRetention = numberOrNull(value) }" />
      </Field>
    </div>
    <div class="pair">
      <Field :label="label('stagingStorageClassName')" :hint="k('restoreClassHint')" :error="errors['pvc.stagingStorageClassName']">
        <Input v-model="fields.pvc.stagingStorageClassName" name="pvc.stagingStorageClassName" autocomplete="off" :disabled="disabled" />
      </Field>
      <Field :label="label('stagingAccessMode')" :hint="k('accessModeHint')" :error="errors['pvc.stagingAccessMode']">
        <Select v-model="fields.pvc.stagingAccessMode" name="pvc.stagingAccessMode" :options="accessModeOptions" :disabled="disabled" />
      </Field>
    </div>
  </fieldset>

  <fieldset class="section">
    <legend class="section__title">{{ label('retention') }}</legend>
    <p class="note">
      <template v-if="cleared('retention')">{{ k('retentionCleared') }}</template>
      <template v-else>{{ editing ? k('retentionHint') : `${k('retentionHint')} ${k('retentionDefault')}` }}</template>
      <Button v-if="cleared('retention')" variant="ghost" size="sm" data-clear="retention" :disabled="disabled" @click="keep('retention')">{{ k('keepOverride') }}</Button>
      <Button v-else-if="removable('retention')" variant="ghost" size="sm" data-clear="retention" :disabled="disabled" @click="remove('retention')">{{ k('removeOverride') }}</Button>
    </p>
    <div class="quad">
      <Field v-for="key in (['keepLast', 'keepDaily', 'keepWeekly', 'keepMonthly'] as const)" :key="key" :label="label(key)" :error="errors[`retention.${key}`]">
        <Input :model-value="cleared('retention') ? null : fields.retention[key]" type="number" :name="`retention.${key}`" :min="0" :disabled="disabled || cleared('retention')"
          @update:model-value="value => (fields.retention[key] = numberOrNull(value))" />
      </Field>
    </div>
    <p v-if="errors['clearRetention']" class="note note--error" role="alert">{{ errors['clearRetention'] }}</p>
  </fieldset>

  <fieldset class="section">
    <legend class="section__title">{{ k('advanced') }}</legend>
    <Field :label="label('image')" :hint="overrideHint('image', 'image')" :error="errors['image'] ?? errors['clearImage']">
      <div class="clearable">
        <Input :model-value="cleared('image') ? '' : fields.image" name="image" autocomplete="off" :disabled="disabled || cleared('image')"
          @update:model-value="value => (fields.image = String(value ?? ''))" />
        <Button v-if="cleared('image')" variant="ghost" data-clear="image" :disabled="disabled" @click="keep('image')">{{ k('keepOverride') }}</Button>
        <Button v-else-if="removable('image')" variant="ghost" data-clear="image" :disabled="disabled" @click="remove('image')">{{ k('removeOverride') }}</Button>
      </div>
    </Field>
    <Field :label="k('deadlineLabel')" :hint="overrideHint('deadline', 'deadlineSeconds')" :error="errors['deadlineSeconds'] ?? errors['clearDeadlineSeconds']">
      <div class="clearable">
        <Input :model-value="cleared('deadlineSeconds') ? null : fields.deadlineSeconds" type="number" name="deadlineSeconds" :min="1" :disabled="disabled || cleared('deadlineSeconds')"
          @update:model-value="value => (fields.deadlineSeconds = numberOrNull(value))" />
        <Button v-if="cleared('deadlineSeconds')" variant="ghost" data-clear="deadlineSeconds" :disabled="disabled" @click="keep('deadlineSeconds')">{{ k('keepOverride') }}</Button>
        <Button v-else-if="removable('deadlineSeconds')" variant="ghost" data-clear="deadlineSeconds" :disabled="disabled" @click="remove('deadlineSeconds')">{{ k('removeOverride') }}</Button>
      </div>
    </Field>
  </fieldset>
</template>

<style scoped>
.section { display: flex; flex-direction: column; gap: var(--ui-space-4); min-width: 0; margin: 0; padding: 0; border: 0; }
.section + .section { margin-top: var(--ui-space-4); }
/* A legend takes no part in the fieldset's flex gap: its own margin spaces it from the first field. */
.section__title { padding: 0; margin-bottom: var(--ui-space-4); font-size: var(--ui-text-md); font-weight: var(--ui-weight-semibold); color: var(--ui-ink); }
.pair { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 14rem), 1fr)); gap: var(--ui-space-4); }
.quad { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 8rem), 1fr)); gap: var(--ui-space-4); }
/* A removable field: the input takes the row, its Remove or Keep button sits at the end. */
.clearable { display: flex; gap: var(--ui-space-2); align-items: center; }
.clearable > :first-child { flex: 1; min-width: 0; }
.note { margin: 0; display: flex; flex-wrap: wrap; align-items: center; gap: var(--ui-space-2); font-size: var(--ui-text-sm); color: var(--ui-muted); }
.note--error { color: var(--ui-danger); }
</style>
