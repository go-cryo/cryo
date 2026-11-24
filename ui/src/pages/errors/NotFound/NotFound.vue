<script setup lang="ts">
// errors.notFound: the catch-all route. No recipe (DESIGN.md exception): a Page with an
// EmptyState that names the address and leads home, inside the shell so the navigation stays.
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import Button from '@/ui/Button/Button.vue'
import EmptyState from '@/ui/EmptyState/EmptyState.vue'
import Page from '@/ui/Page/Page.vue'
import PageHeader from '@/ui/PageHeader/PageHeader.vue'
import { messages } from './messages'

const { t } = useI18n({ useScope: 'global', messages })
const route = useRoute()
</script>

<template>
  <Page data-page="errors.notFound" width="content">
    <PageHeader :title="t('errors.notFound.title')" />
    <EmptyState :title="t('errors.notFound.nothing', { path: route.fullPath })" :description="t('errors.notFound.description')" icon="alert-circle">
      <template #action><Button variant="primary" :to="{ name: 'home' }">{{ t('errors.notFound.home') }}</Button></template>
    </EmptyState>
  </Page>
</template>
