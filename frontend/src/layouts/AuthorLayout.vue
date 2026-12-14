<script setup lang="ts">
import { provide, ref } from "vue"
import { logoutLock, type AuthorExit } from "@/composables/use-write-navigation"
import { useUiStore } from "@/stores/ui"
import { RouterLink, RouterView, useRouter } from "vue-router"
import { useAuthSession } from "@/services/auth-session"

const router = useRouter()
const authSession = useAuthSession()
const ui = useUiStore()
const exit: AuthorExit = { locked: false }
const leaving = ref(false)
provide(logoutLock, exit)

/** 清除本地短期令牌并返回公共首页。 */
const logout = async (): Promise<void> => {
  if (leaving.value) return
  if (exit.locked) {
    ui.showToast("warning", "暂时无法退出", "请等待保存或图片上传结束")
    return
  }
  leaving.value = true
  exit.release?.()
  authSession.logout()
  try {
    const failure = await router.replace("/")
    if (failure && router.currentRoute.value.meta["requiresAuth"]) window.location.replace("/")
  } catch {
    window.location.replace("/")
  }
}

</script>

<template>
  <div v-if="!leaving" data-layout="author" class="min-h-[100dvh] bg-canvas text-text-primary">
    <a href="#author-main" class="sr-only focus:not-sr-only">跳到写作区域</a>
    <header class="border-b border-border-subtle bg-surface">
      <nav class="mx-auto flex h-[var(--layout-nav-height)] max-w-[var(--layout-container)] items-center justify-between px-6" aria-label="作者导航">
        <RouterLink to="/" class="font-display text-xl font-semibold">SCYG 写作台</RouterLink>
        <div class="flex items-center gap-2 text-sm">
          <RouterLink class="rounded-lg px-4 py-3 hover:bg-surface-hover" to="/author/articles/new">新文章</RouterLink>
          <RouterLink class="rounded-lg px-4 py-3 hover:bg-surface-hover" to="/author/taxonomy">分类与标签</RouterLink>
          <RouterLink class="rounded-lg px-4 py-3 hover:bg-surface-hover" to="/author/ai">AI 工作台</RouterLink>
          <button type="button" class="rounded-lg px-4 py-3 hover:bg-surface-hover" @click="logout">退出登录</button>
        </div>
      </nav>
    </header>
    <main id="author-main" class="mx-auto max-w-[var(--layout-container)] px-6 py-8"><RouterView /></main>
  </div>
</template>
