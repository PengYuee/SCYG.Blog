<script setup lang="ts">
import { computed, watch } from "vue"
import { RouterView } from "vue-router"
import AppToast from "@/components/shared/AppToast.vue"
import ThemeSwitcher from "@/components/shared/ThemeSwitcher.vue"
import { useAuthSession } from "@/services/auth-session"
import { useUiStore } from "@/stores/ui"

const { suspended, currentState } = useAuthSession()
const ui = useUiStore()
// 全局通知可能含作者输入的名称；复核时隐藏，确认身份改变后丢弃。
const owner = computed<string | undefined>(previous => {
  if (suspended.value) return previous
  const state = currentState()
  return state.kind === "authenticated" ? state.session.user.id : undefined
})
watch(owner, (_, previous) => {
  if (previous) for (const toast of ui.toasts) ui.dismissToast(toast.id)
})
</script>

<template>
  <RouterView />
  <AppToast v-if="!suspended" />
  <ThemeSwitcher />
</template>
