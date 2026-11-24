<script setup lang="ts">
// Placeholder of repositories.list until its WP8 page lane builds it (build-page workbook, docs/ui/workbooks/build-page/).
import { useRoute } from 'vue-router'
import Page from '@/ui/Page/Page.vue'
import PageHeader from '@/ui/PageHeader/PageHeader.vue'

const route = useRoute()
</script>

<template>
  <Page data-page="repositories.list">
    <PageHeader :title="route.meta.title ?? ''" />
  </Page>
</template>
