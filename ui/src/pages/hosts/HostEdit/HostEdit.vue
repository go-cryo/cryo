<script setup lang="ts">
// hosts.edit (DetailPage recipe, the edit form on its own route): DetailForm over useLiveForm on
// the live host; Save sends only the touched fields (an empty one keeps the server's value; the
// access keys are never read back, so they start empty, the region shows the stored one), then
// back to the host.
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
  pick: (host: HostItem): Required<Omit<UpdateHostPayload, 'clearAwsCredentials' | 'clearAwsDefaultRegion'>> => ({ baseUrl: host.baseUrl, awsAccessKeyId: '', awsSecretAccessKey: '', awsDefaultRegion: host.awsDefaultRegion ?? '' }),
})
const { error } = form
const notFound = computed(() => error.value instanceof ApiError && error.value.code === 'not_found')
const refusal = computed(() => (error.value instanceof ApiError && error.value.code === 'forbidden' ? t('ui.forbidden') : error.value?.message))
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
          <p class="keep">{{ t('hosts.edit.keep') }}</p>
          <Field :label="t('hosts.fields.awsAccessKeyId')" :error="errors['awsAccessKeyId']">
            <Input v-model="fields.awsAccessKeyId" name="awsAccessKeyId" autocomplete="off" spellcheck="false" :disabled="disabled" />
          </Field>
          <Field :label="t('hosts.fields.awsSecretAccessKey')" :error="errors['awsSecretAccessKey']">
            <Input v-model="fields.awsSecretAccessKey" type="password" name="awsSecretAccessKey" autocomplete="new-password" :disabled="disabled" />
          </Field>
          <Field :label="t('hosts.fields.awsDefaultRegion')" :hint="t('hosts.edit.regionKeep')" :error="errors['awsDefaultRegion']">
            <Input v-model="fields.awsDefaultRegion" name="awsDefaultRegion" autocomplete="off" :disabled="disabled" />
          </Field>
        </template>
      </template>
    </DetailForm>
  </Page>
</template>

<style scoped>
.group { font-size: var(--ui-text-md); font-weight: var(--ui-weight-medium); margin-top: var(--ui-space-2); }
.keep { color: var(--ui-muted); font-size: var(--ui-text-sm); margin-top: calc(-1 * var(--ui-space-3)); }
</style>
