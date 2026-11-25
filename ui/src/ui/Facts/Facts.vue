<!-- cryo Facts (project piece, not copied) -->
<script setup lang="ts">
// Facts: the label and value pairs of a record (a host's type and URL, a run's start and end) as
// one description list, so every detail page and sheet sets them alike. The page writes the
// <dt>/<dd> pairs; attributes such as aria-busy land on the <dl>.
</script>

<template>
  <dl class="ui-facts"><slot /></dl>
</template>

<style scoped>
.ui-facts {
  display: grid;
  grid-template-columns: fit-content(40%) minmax(0, 1fr);
  gap: var(--ui-space-2) var(--ui-space-4);
  align-items: baseline;
  margin: 0;
  font-size: var(--ui-text-sm);
}
.ui-facts :slotted(dt) { color: var(--ui-muted); }
.ui-facts :slotted(dd) { margin: 0; min-width: 0; overflow-wrap: anywhere; }
/* A link alone in a value is a control: on touch screens it reaches the 44px target (D9). */
@media (pointer: coarse) {
  .ui-facts :slotted(dd) > a:only-child { display: inline-flex; align-items: center; min-height: var(--ui-touch-min); }
}
</style>
