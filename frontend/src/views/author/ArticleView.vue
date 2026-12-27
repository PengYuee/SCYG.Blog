<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from "vue"
import { RouterLink, useRoute, useRouter } from "vue-router"
import ArticleByline from "@/components/article/ArticleByline.vue"
import MarkdownRenderer from "@/components/article/MarkdownRenderer.vue"
import AppModal from "@/components/shared/AppModal.vue"
import { useWriteNavigation } from "@/composables/use-write-navigation"
import { HttpRequestError } from "@/request/http-error"
import { parseLegacyArticleId } from "@/router/query"
import { useAuthorRuntime } from "@/services/author-runtime"
import { outcomeUnknown } from "@/services/mutation-guard"
import { useUiStore } from "@/stores/ui"
import { articleStatusLabels, type ArticleDetail } from "@/types/article"

const runtime = useAuthorRuntime()
const route = useRoute()
const router = useRouter()
const ui = useUiStore()
const article = shallowRef<ArticleDetail>()
const error = ref("")
let generation = 0

const actions = {
  publish: { label: "发布", result: "发布后所有访客都能阅读该文章。" },
  archive: { label: "归档", result: "归档后文章不再公开，且不能恢复、编辑或删除。" },
  delete: { label: "删除", result: "删除后无法恢复该文章。" },
} as const
type Action = keyof typeof actions
const pending = ref<Action>()
const writing = ref(false)
useWriteNavigation(() => writing.value)
const available = computed(() => {
  const status = article.value?.status
  const access = runtime.access
  return {
    publish: access.publish && status === 1,
    archive: access.archive && status === 2,
    delete: access.delete && (status === 1 || status === 2),
  }
})

async function confirmAction() {
  const target = article.value
  const action = pending.value
  if (!target || !action || !available.value[action] || writing.value) return
  const own = generation
  const label = actions[action].label
  writing.value = true
  try {
    const result = await runtime.guard.execute<ArticleDetail | void>(action, () =>
      runtime.articles[action]({ id: target.id, version: target.version }))
    if (own !== generation) return
    if (!result.ok) {
      ui.showToast("error", `${label}被阻止`, result.error.reason)
      return
    }
    if (result.value) article.value = result.value
    ui.showToast("success", `文章已${label}`)
  } catch (cause) {
    if (own !== generation) return
    const status = cause instanceof HttpRequestError ? cause.status : undefined
    if (status === 403) {
      ui.showToast("error", `没有${label}权限`, "该操作未获授权")
    } else {
      // 不用旧快照继续操作，也不推断未知写入是否成功。
      article.value = undefined
      error.value = outcomeUnknown(cause) ? `${label}结果未确认，请重新加载后核对。`
        : status === 404 ? "文章不存在或已被删除。"
        : status === 412 || status === 409 ? "文章版本或状态已变化，请重新加载后核对。" : `${label}失败，请重新加载文章。`
    }
    return
  } finally {
    writing.value = false
    pending.value = undefined
  }
  if (action === "delete") {
    article.value = undefined
    error.value = "文章已删除。"
    await router.replace({ name: "author-articles" })
  }
}

async function load() {
  const own = ++generation
  pending.value = undefined
  const id = parseLegacyArticleId(route.params["id"])
  article.value = undefined
  error.value = ""
  if (id === null || !Number.isSafeInteger(id)) {
    error.value = "文章标识无效。"
    return
  }
  try {
    const result = await runtime.articles.detail(id)
    if (generation === own) article.value = result
  } catch (cause) {
    if (generation !== own) return
    const status = cause instanceof HttpRequestError ? cause.status : undefined
    error.value = status === 403 ? "没有查看管理文章的权限。" : status === 404 ? "文章不存在或已被删除。" : "文章暂时无法加载。"
  }
}
watch(() => route.params["id"], load, { immediate: true })
onBeforeUnmount(() => { generation++ })
</script>

<template>
  <div class="mx-auto grid max-w-[var(--layout-reading-measure)] gap-5">
    <RouterLink to="/author/articles" class="inline-flex min-h-11 items-center justify-self-start text-accent hover:underline">返回文章管理</RouterLink>
    <div v-if="error" role="alert" class="flex items-center gap-4">
      <p>{{ error }}</p>
      <button type="button" class="min-h-11 px-3 text-accent hover:underline" @click="load">重新加载</button>
    </div>
    <p v-else-if="!article" role="status">正在加载文章…</p>
    <article v-else class="grid min-w-0 gap-6">
      <header class="grid gap-4 border-b border-border-subtle pb-5">
        <h1 class="break-words font-display text-3xl font-bold">{{ article.title }}</h1>
        <div class="flex flex-wrap items-center gap-4 text-sm text-text-secondary">
          <ArticleByline :author="article.author" />
          <span class="break-all">{{ article.articleType.name }}</span>
          <time :datetime="article.createdAt">{{ article.createdAt.slice(0, 10) }}</time>
          <span class="font-semibold text-text-primary">{{ articleStatusLabels[article.status] }}</span>
          <span>版本 {{ article.version }}</span>
        </div>
        <div v-if="article.status !== 3 && (runtime.access.edit || available.publish || available.archive || available.delete)"
          class="flex items-center gap-3 text-sm font-semibold">
          <RouterLink v-if="runtime.access.edit" :to="`/author/articles/${article.id}/edit`" class="rounded-lg bg-accent-soft px-4 py-3 text-accent hover:bg-surface-hover">编辑文章</RouterLink>
          <template v-for="(item, action) in actions" :key="action">
            <button v-if="available[action]" type="button" class="min-h-11 rounded-lg px-4 hover:bg-surface-hover"
              :class="action === 'delete' ? 'text-error' : 'text-accent'" :disabled="writing" @click="pending = action">{{ item.label }}</button>
          </template>
        </div>
      </header>
      <MarkdownRenderer :markdown="article.markdown" :document-title="article.title" reading />
      <AppModal v-if="pending && available[pending]" :open="true" :title="`确认${actions[pending].label}文章？`"
        :description="actions[pending].result" @close="!writing && (pending = undefined)">
        <p class="break-words">{{ article.title }} · 版本 {{ article.version }}</p>
        <template #footer>
          <button type="button" class="min-h-11 rounded-lg px-4 hover:bg-surface-hover" :disabled="writing" @click="pending = undefined">取消</button>
          <button type="button" class="min-h-11 rounded-lg px-4 font-semibold disabled:opacity-60" :class="pending === 'delete' ? 'bg-error-soft text-error' : 'bg-accent-soft text-accent'"
            :disabled="writing" @click="confirmAction">{{ writing ? "正在提交…" : `确认${actions[pending].label}` }}</button>
        </template>
      </AppModal>
    </article>
  </div>
</template>
