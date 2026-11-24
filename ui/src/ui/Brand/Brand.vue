<script setup lang="ts">
// Brand: cryo's logo and name, for AppShell's `brand` slot and the login page's `logo` slot.
// A project piece, not from govengers/ui. The logo is decorative: the name next to it says it.
defineProps<{ name: string }>()
</script>

<template>
  <span class="ui-brand">
    <img class="ui-brand__logo" src="/icon.png" alt="" width="32" height="32">
    <span class="ui-brand__name">{{ name }}</span>
  </span>
</template>

<style scoped>
.ui-brand { display: flex; align-items: center; gap: var(--ui-space-2); min-width: 0; }
.ui-brand__logo { inline-size: 2rem; block-size: 2rem; flex: none; }
.ui-brand__name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-weight: var(--ui-weight-semibold); }
</style>
