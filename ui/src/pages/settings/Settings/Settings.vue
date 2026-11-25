<!-- govengers/ui SettingsPage @ 9fe8ba1 -->
<script setup lang="ts">
// SettingsPage recipe (D8, building-a-settings-page) for cryo's controller-wide defaults: one Card
// per concern, each its own form. The backup job defaults are one form with one Save over the live
// settings record; the theme applies at once. Two short cards need none of the recipe's tabs,
// profile, notifications or danger zone.
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { calls, live } from '@/api/api'
import type { Retention, SettingsItem, UpdateSettingsPayload } from '@/api/types'
import { useLiveConnection } from '@/api/vue'
import Button from '@/ui/Button/Button.vue'
import Card from '@/ui/Card/Card.vue'
import Field from '@/ui/Field/Field.vue'
import Input from '@/ui/Input/Input.vue'
import Page from '@/ui/Page/Page.vue'
import PageHeader from '@/ui/PageHeader/PageHeader.vue'
import RadioGroup from '@/ui/RadioGroup/RadioGroup.vue'
import { toast } from '@/ui/Toast/toast'
import { useAgentAction } from '@/ui/agent/registry'
import DetailForm from '@/ui/blocks/DetailForm/DetailForm.vue'
import { useLiveForm } from '@/ui/blocks/LiveForm/liveForm'
import { useTheme, type Theme } from '@/ui/theme'
import { updateSettings } from './actions'
import { messages } from './messages'
import { duration, normalizeRetention, retentionKeys } from './settings'

const { t, locale } = useI18n({ useScope: 'global', messages })
const connection = useLiveConnection()

// Every field of the settings record; Save sends the touched ones.
const defaults = useLiveForm({
  target: live.settings,
  params: {},
  call: calls.updateSettings,
  pick: (settings: SettingsItem): UpdateSettingsPayload => ({
    defaultStorageClassName: settings.defaultStorageClassName,
    // The server replaces the whole policy: the form sends it as one value.
    defaultRetention: normalizeRetention(settings.defaultRetention ?? {}),
    jobTTLSeconds: settings.jobTTLSeconds,
    jobDeadlineSeconds: settings.jobDeadlineSeconds,
    clearDefaultRetention: false,
  }),
})
// Remove puts the stored policy back before it sets the flag: Save then sends the flag alone (the
// server refuses it together with a policy).
const storedRetention = computed(() => normalizeRetention(defaults.item.value?.defaultRetention ?? {}))
const hasRetention = computed(() => Object.keys(storedRetention.value).length > 0)
function removeRetention(): void {
  Object.assign(defaults.fields, { defaultRetention: storedRetention.value, clearDefaultRetention: true })
}
function setRetention(key: keyof Retention, value: string | number | null | undefined): void {
  defaults.fields.defaultRetention = normalizeRetention({ ...defaults.fields.defaultRetention, [key]: typeof value === 'number' && !Number.isNaN(value) ? value : 0 })
}

// What the server applies for a run history of 0 (model.DefaultJobTTLSeconds).
const defaultTTLSeconds = 604800
const ttl = computed(() => duration(defaults.fields.jobTTLSeconds || defaultTTLSeconds, locale.value))
const deadline = computed(() => duration(defaults.fields.jobDeadlineSeconds ?? 0, locale.value))

// Appearance: this browser only (useTheme keeps it in localStorage).
const { theme, set: setTheme } = useTheme()
const themes = computed(() => [
  { value: 'auto', label: t('settings.appearance.auto') },
  { value: 'light', label: t('settings.appearance.light') },
  { value: 'dark', label: t('settings.appearance.dark') },
])

const saved = (): void => { toast({ message: t('settings.saved'), variant: 'success' }) }

useAgentAction(updateSettings, params => connection.value.call(calls.updateSettings, {}, params as UpdateSettingsPayload))
</script>

<template>
  <Page data-page="settings.general" width="content">
    <PageHeader :title="t('settings.title')" :subtitle="t('settings.subtitle')" />

    <DetailForm :form="defaults" :title="t('settings.defaults.title')" action="updateSettings" @saved="saved">
      <template #default="{ fields, errors, disabled }">
        <Field :label="t('settings.defaults.storageClass')" :hint="t('settings.defaults.storageClassHint')" :error="errors['defaultStorageClassName']">
          <Input v-model="fields.defaultStorageClassName" name="defaultStorageClassName" autocomplete="off" :disabled="disabled" />
        </Field>
        <Field :label="t('settings.defaults.retention')" :hint="fields.clearDefaultRetention ? t('settings.defaults.retentionCleared') : t('settings.defaults.retentionHint')"
          :error="errors['defaultRetention'] ?? errors['clearDefaultRetention']" group>
          <div class="settings__retention">
            <Field v-for="key in retentionKeys" :key="key" :label="t(`settings.defaults.${key}`)" :error="errors[`defaultRetention.${key}`]">
              <Input
                type="number"
                :name="`defaultRetention.${key}`"
                :model-value="fields.clearDefaultRetention ? null : fields.defaultRetention?.[key]"
                min="0"
                step="1"
                :disabled="disabled || fields.clearDefaultRetention"
                @update:model-value="value => setRetention(key, value)"
              />
            </Field>
          </div>
          <div v-if="fields.clearDefaultRetention || hasRetention" class="settings__clear">
            <Button v-if="fields.clearDefaultRetention" variant="ghost" size="sm" data-clear="defaultRetention" :disabled="disabled" @click="fields.clearDefaultRetention = false">
              {{ t('settings.defaults.keepRetention') }}
            </Button>
            <Button v-else variant="ghost" size="sm" data-clear="defaultRetention" :disabled="disabled" @click="removeRetention">{{ t('settings.defaults.removeRetention') }}</Button>
          </div>
        </Field>
        <Field :label="t('settings.workers.ttl')" :hint="t('settings.workers.ttlHint', { duration: ttl })" :error="errors['jobTTLSeconds']" required>
          <Input v-model="fields.jobTTLSeconds" type="number" name="jobTTLSeconds" min="0" step="1" required :disabled="disabled" />
        </Field>
        <Field :label="t('settings.workers.deadline')" :hint="t('settings.workers.deadlineHint', { duration: deadline })" :error="errors['jobDeadlineSeconds']" required>
          <Input v-model="fields.jobDeadlineSeconds" type="number" name="jobDeadlineSeconds" min="1" step="1" required :disabled="disabled" />
        </Field>
      </template>
    </DetailForm>

    <Card :title="t('settings.appearance.title')" as="section">
      <Field :label="t('settings.appearance.theme')" :hint="t('settings.appearance.themeHint')" group>
        <RadioGroup :model-value="theme" name="theme" :options="themes" @update:model-value="value => setTheme(value as Theme)" />
      </Field>
    </Card>
  </Page>
</template>

<style scoped>
.settings__clear { display: flex; }
.settings__retention { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(9rem, 100%), 1fr)); gap: var(--ui-space-4); }
</style>
