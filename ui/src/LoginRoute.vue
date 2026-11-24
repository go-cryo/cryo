<script setup lang="ts">
// govengers/ui start-project LoginRoute.vue @ 9fe8ba1
// The login and signed-out routes: LoginPage wired to the session. No DevLogin: the server
// mounts no dev login.
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import LoginPage from './pages/LoginPage/LoginPage.vue'
import { loginWith } from './router'

defineProps<{ state?: 'login' | 'loggedOut' | undefined }>()

const route = useRoute()
const login = computed(() => loginWith(route.query['redirect']))
</script>

<template>
  <LoginPage :state="state ?? 'login'" :login="login" :login-route="{ name: 'login' }" />
</template>
