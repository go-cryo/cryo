<script setup lang="ts">
// Placeholder of backupjobs.detail until its WP8 page lane builds it (build-page workbook, docs/ui/workbooks/build-page/).
import { useRoute } from 'vue-router'
import Page from '@/ui/Page/Page.vue'
import PageHeader from '@/ui/PageHeader/PageHeader.vue'

defineProps<{ namespace: string; name: string }>()
const route = useRoute()
</script>

<template>
  <Page data-page="backupjobs.detail">
    <PageHeader :title="route.meta.title ?? ''" />
  </Page>
</template>
