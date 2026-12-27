<script setup lang="ts">
import { computed, provide, ref, watch } from "vue"
import { logoutLock, type AuthorExit } from "@/composables/use-write-navigation"
import { onBeforeRouteUpdate, RouterLink, RouterView, useRoute, useRouter } from "vue-router"
import LogoutButton from "@/components/shared/LogoutButton.vue"
import { loginUrl } from "@/request/api/auth"
import { authorRedirect } from "@/router/guards"
import { currentAccess } from "@/services/author-access"
import { authorSuspendedKey, useAuthSession } from "@/services/auth-session"

const auth = useAuthSession()
const { suspended } = auth
const state = computed(auth.currentState)
const access = computed(() => currentAccess(state.value))
const route = useRoute()
const router = useRouter()
const redirect = computed(() => authorRedirect(route, state.value))
// 首次恢复、换号与权限更新都可能发生在路由守卫放行布局之后。
watch(redirect, target => {
  if (target) void router.replace(target)
}, { immediate: true, flush: "post" })
const exit: AuthorExit = { locked: false }
const leaving = ref(false)
provide(logoutLock, exit)
provide(authorSuspendedKey, suspended)
// 新建保存可能在复核中完成；阻止自动切页，沿用编辑器已有的手动进入编辑地址入口。
onBeforeRouteUpdate(() => !suspended.value)
// 暂停只保留原地址已挂载的页面，不能靠旧身份挂载新页面。换号时由 key 销毁旧子树。
const workspace = computed<{ userId: string; path: string } | undefined>(previous => {
  if (leaving.value || !route.meta.access || Object.keys(route.query).length) return undefined
  if (suspended.value) return previous?.path === route.fullPath ? previous : undefined
  if (state.value.kind !== "authenticated" || redirect.value) return undefined
  return { userId: state.value.session.user.id, path: route.fullPath }
})
</script>

<template>
  <div data-layout="author" class="min-h-[100dvh] bg-canvas text-text-primary">
    <a href="#author-main" class="sr-only focus:not-sr-only">跳到写作区域</a>
    <header class="border-b border-border-subtle bg-surface">
      <nav class="mx-auto flex h-[var(--layout-nav-height)] max-w-[var(--layout-container)] items-center justify-between px-6" aria-label="作者导航">
        <RouterLink to="/" class="font-display text-xl font-semibold">SCYG 写作台</RouterLink>
        <div v-if="state.kind === 'authenticated'" class="flex items-center gap-2 text-sm">
          <RouterLink v-if="access.read" to="/author/articles" class="rounded-lg px-4 py-3 hover:bg-surface-hover" active-class="bg-accent-soft text-accent">文章管理</RouterLink>
          <RouterLink v-if="access.create" to="/author/articles/new" class="rounded-lg px-4 py-3 hover:bg-surface-hover" active-class="bg-accent-soft text-accent">新建文章</RouterLink>
          <RouterLink v-if="access.taxonomy" to="/author/taxonomy" class="rounded-lg px-4 py-3 hover:bg-surface-hover" active-class="bg-accent-soft text-accent">分类与标签</RouterLink>
          <RouterLink v-if="access.ai" to="/author/ai" class="rounded-lg px-4 py-3 hover:bg-surface-hover" active-class="bg-accent-soft text-accent">AI 工作台</RouterLink>
          <LogoutButton :exit="exit" class="rounded-lg px-4 py-3 hover:bg-surface-hover" @pending="leaving = $event" />
        </div>
      </nav>
    </header>
    <main id="author-main" class="mx-auto max-w-[var(--layout-container)] px-6 py-8">
      <p v-if="leaving || state.kind === 'restoring'" role="status">{{ leaving ? "正在退出…" : "正在确认登录状态…" }}</p>
      <template v-else-if="state.kind === 'authenticated'">
        <p v-if="Object.keys(route.query).length" role="alert">写作台参数无效。</p>
      </template>
      <section v-else class="mx-auto grid max-w-md gap-4 rounded-[var(--radius-card)] border border-border-subtle bg-surface p-8">
        <h1 class="font-display text-2xl font-semibold">写作台</h1>
        <template v-if="state.kind === 'unavailable'">
          <p role="alert">会话服务暂不可用。</p>
          <button type="button" class="min-h-11 rounded-lg bg-accent-soft text-accent hover:bg-surface-hover" @click="auth.restore()">重新确认登录状态</button>
        </template>
        <template v-else>
          <p v-if="state.kind === 'denied'" role="alert">该账号未获准访问博客。</p>
          <p v-else>{{ state.kind === "expired" ? state.reason : "请先登录后访问写作台。" }}</p>
          <a :href="loginUrl(route.fullPath)" class="rounded-lg bg-accent-soft px-4 py-3 text-center text-accent hover:bg-surface-hover">{{ state.kind === "denied" ? "切换账号" : "前往 IAM 登录" }}</a>
        </template>
        <RouterLink to="/" class="py-3 text-center text-accent hover:underline">返回首页</RouterLink>
      </section>
      <div v-if="workspace" v-show="!suspended" :inert="suspended">
        <RouterView :key="workspace.userId" />
      </div>
    </main>
  </div>
</template>
