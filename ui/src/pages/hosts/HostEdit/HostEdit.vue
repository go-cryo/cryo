<script setup lang="ts">
// hosts.edit (DetailPage recipe, the edit form on its own route): DetailForm over useLiveForm on
// the live host; Save sends only the touched fields (an empty one keeps the server's value; the
// access keys are never read back, so they start empty, the region shows the stored one), then
// back to the host. Remove sets a clear flag and puts the field back to its stored value, so Save
// never sends a flag together with a value for the same field (the server refuses that).
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter, type RouteLocationRaw } from 'vue-router'
import { calls, live } from '@/api/api'
import { ApiError } from '@/api/runtime'
import type { HostItem, UpdateHostPayload } from '@/api/types'
import { useLiveConnection } from '@/api/vue'
import Banner from '@/ui/Banner/Banner.vue'
import Button from '@/ui/Button/Button.vue'
import EmptyState from '@/ui/EmptyState/EmptyState.vue'
import Field from '@/ui/Field/Field.vue'
import Input from '@/ui/Input/Input.vue'
import Page from '@/ui/Page/Page.vue'
import PageHeader from '@/ui/PageHeader/PageHeader.vue'
import { toast } from '@/ui/Toast/toast'
import { useAgentAction } from '@/ui/agent/registry'
import DetailForm from '@/ui/blocks/DetailForm/DetailForm.vue'
import { useLiveForm } from '@/ui/blocks/LiveForm/liveForm'
import { inferHostType } from '../host'
import { updateHost } from './actions'
import { messages } from './messages'
import { reason } from '../../repositories/repository'

/** The route passes its params as props (`props: true`). */
const props = defineProps<{ namespace: string; name: string }>()
const { t } = useI18n({ useScope: 'global', messages })
const router = useRouter()
const connection = useLiveConnection()
const params = () => ({ namespace: props.namespace, name: props.name })
const detailRoute = computed((): RouteLocationRaw => ({ name: 'host-detail', params: params() }))

const form = useLiveForm({
  target: live.host,
  params,
  call: calls.updateHost,
  pick: (host: HostItem): Required<UpdateHostPayload> => ({
    baseUrl: host.baseUrl, awsAccessKeyId: '', awsSecretAccessKey: '', awsDefaultRegion: host.awsDefaultRegion ?? '', clearAwsCredentials: false, clearAwsDefaultRegion: false,
  }),
})
const storedRegion = computed(() => form.item.value?.awsDefaultRegion ?? '')
function removeCredentials(): void {
  Object.assign(form.fields, { awsAccessKeyId: '', awsSecretAccessKey: '', clearAwsCredentials: true })
}
function removeRegion(): void {
  Object.assign(form.fields, { awsDefaultRegion: storedRegion.value, clearAwsDefaultRegion: true })
}
const { error } = form
const notFound = computed(() => error.value instanceof ApiError && error.value.code === 'not_found')
const refusal = computed(() => {
  if (error.value instanceof ApiError && error.value.code === 'forbidden') return t('ui.forbidden')
  return error.value ? `${t('hosts.edit.loadFailed')} ${reason(error.value)}` : undefined
})
const type = computed(() => inferHostType(form.fields.baseUrl ?? ''))

async function saved(): Promise<void> {
  toast({ message: t('hosts.edit.saved', { name: props.name }), variant: 'success' })
  await router.push(detailRoute.value)
}

useAgentAction(updateHost, body => connection.value.call(calls.updateHost, params(), body as UpdateHostPayload))
</script>

<template>
  <Page data-page="hosts.edit" width="content">
    <PageHeader :title="t('hosts.edit.title', { name })" :subtitle="namespace" :back="detailRoute" :back-label="t('hosts.edit.back')" />

    <EmptyState v-if="notFound" icon="server" :title="t('hosts.edit.notFound')" :description="t('hosts.edit.notFoundHint')">
      <template #action><Button :to="{ name: 'hosts' }">{{ t('hosts.edit.backToList') }}</Button></template>
    </EmptyState>
    <Banner v-else-if="error" variant="danger">
      {{ refusal }}
      <template #action><Button size="sm" @click="form.retry()">{{ t('ui.retry') }}</Button></template>
    </Banner>
    <DetailForm v-else :form="form" :title="t('hosts.edit.details')" action="updateHost" @saved="saved" @cancelled="router.push(detailRoute)">
      <template #default="{ fields, errors, disabled }">
        <Field :label="t('hosts.fields.baseUrl')" :hint="t('hosts.baseUrlHint')" :error="errors['baseUrl']" required>
          <Input v-model="fields.baseUrl" name="baseUrl" autocomplete="off" spellcheck="false" :disabled="disabled" />
        </Field>
        <template v-if="type === 's3'">
          <h3 class="group">{{ t('hosts.credentials') }}</h3>
          <p class="keep">
            {{ fields.clearAwsCredentials ? t('hosts.edit.keysCleared') : t('hosts.edit.keep') }}
            <Button v-if="fields.clearAwsCredentials" variant="ghost" size="sm" data-clear="awsCredentials" :disabled="disabled" @click="fields.clearAwsCredentials = false">
              {{ t('hosts.edit.keepKeys') }}
            </Button>
            <Button v-else variant="ghost" size="sm" data-clear="awsCredentials" :disabled="disabled" @click="removeCredentials">{{ t('hosts.edit.removeKeys') }}</Button>
          </p>
          <p v-if="errors['clearAwsCredentials']" class="keep keep--error" role="alert">{{ errors['clearAwsCredentials'] }}</p>
          <Field :label="t('hosts.fields.awsAccessKeyId')" :error="errors['awsAccessKeyId']">
            <Input v-model="fields.awsAccessKeyId" name="awsAccessKeyId" autocomplete="off" spellcheck="false" :disabled="disabled || fields.clearAwsCredentials" />
          </Field>
          <Field :label="t('hosts.fields.awsSecretAccessKey')" :error="errors['awsSecretAccessKey']">
            <Input v-model="fields.awsSecretAccessKey" type="password" name="awsSecretAccessKey" autocomplete="new-password" :disabled="disabled || fields.clearAwsCredentials" />
          </Field>
          <Field :label="t('hosts.fields.awsDefaultRegion')" :hint="fields.clearAwsDefaultRegion ? t('hosts.edit.regionCleared') : storedRegion ? t('hosts.edit.regionKeep') : undefined"
            :error="errors['awsDefaultRegion'] ?? errors['clearAwsDefaultRegion']">
            <div class="clearable">
              <Input :model-value="fields.clearAwsDefaultRegion ? '' : fields.awsDefaultRegion" name="awsDefaultRegion" autocomplete="off" :disabled="disabled || fields.clearAwsDefaultRegion"
                @update:model-value="value => (fields.awsDefaultRegion = String(value ?? ''))" />
              <Button v-if="fields.clearAwsDefaultRegion" variant="ghost" data-clear="awsDefaultRegion" :disabled="disabled" @click="fields.clearAwsDefaultRegion = false">
                {{ t('hosts.edit.keepRegion') }}
              </Button>
              <Button v-else-if="storedRegion" variant="ghost" data-clear="awsDefaultRegion" :disabled="disabled" @click="removeRegion">{{ t('hosts.edit.removeRegion') }}</Button>
            </div>
          </Field>
        </template>
      </template>
    </DetailForm>
  </Page>
</template>

<style scoped>
.group { font-size: var(--ui-text-md); font-weight: var(--ui-weight-medium); margin-top: var(--ui-space-2); }
.keep { display: flex; flex-wrap: wrap; align-items: center; gap: var(--ui-space-2); color: var(--ui-muted); font-size: var(--ui-text-sm); margin-top: calc(-1 * var(--ui-space-3)); }
.keep--error { color: var(--ui-danger); }
/* The region input takes the row, its Remove or Keep button sits at the end. */
.clearable { display: flex; gap: var(--ui-space-2); align-items: center; }
.clearable > :first-child { flex: 1; min-width: 0; }
</style>
