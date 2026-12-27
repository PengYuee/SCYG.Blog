<script setup lang="ts">
import { computed } from "vue"
import { RouterLink, useRoute } from "vue-router"
import PublicLayout from "@/layouts/PublicLayout.vue"
import { loginUrl } from "@/request/api/auth"
import { useAuthSession } from "@/services/auth-session"

const route = useRoute()
const authSession = useAuthSession()
const state = computed(authSession.currentState)
const errorMessage = computed(() => {
  if (Object.keys(route.query).some(key => key !== "error")) return "登录参数无效。"
  switch (route.query["error"]) {
    case "denied": return "该账号未获准访问博客。"
    case "exchange": return state.value.kind === "authenticated" ? "本次登录未完成，原会话仍有效。" : "本次登录未完成，请重新发起登录。"
    case "unavailable": return "登录服务暂不可用。"
    case "invalid": return "登录请求无效或已过期，请重新登录。"
    case undefined: return state.value.kind === "expired" ? state.value.reason : ""
    default: return "登录参数无效。"
  }
})
</script>

<template>
  <PublicLayout title="登录" content-id="login-content">
    <section class="mx-auto max-w-md rounded-[var(--radius-card)] border border-border-subtle bg-surface p-8 shadow-[var(--shadow-card)]" aria-labelledby="login-heading">
      <h2 id="login-heading" class="font-display text-2xl font-semibold">统一身份登录</h2>
      <p v-if="errorMessage" role="alert" class="mt-4 rounded-lg border border-error bg-error-soft px-4 py-3 text-sm text-error">{{ errorMessage }}</p>
      <p v-if="state.kind === 'restoring'" class="mt-4" role="status">正在确认登录状态…</p>
      <p v-else-if="state.kind === 'authenticated'" class="mt-4">当前已登录。</p>
      <a v-else :href="loginUrl('/')" class="mt-6 flex min-h-11 items-center justify-center rounded-lg bg-accent px-5 font-semibold text-canvas">前往 IAM 登录</a>
      <RouterLink to="/" class="mt-4 block text-center text-accent">返回首页</RouterLink>
    </section>
  </PublicLayout>
</template>
