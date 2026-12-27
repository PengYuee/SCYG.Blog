<script setup lang="ts">
import { onBeforeUnmount, ref, shallowRef } from "vue"
import type { ArticleDetail } from "@/types/article"
import type { AuthorRuntime } from "@/services/author-runtime"
import type { EditorDraft } from "@/composables/use-editor-draft"
import { HttpRequestError } from "@/request/http-error"
import { trimContent } from "@/utils/content-text"

const props = defineProps<{
  articles: AuthorRuntime["articles"]
  submitted: EditorDraft
  id: number | undefined
  conflict: boolean
  canEdit: boolean
  busy: boolean
  tryBeginRead: () => boolean
  reloadOptions: () => Promise<void>
  rejectedVersion: number | undefined
}>()
const emit = defineEmits<{ reconcile: [article: ArticleDetail | null]; finished: []; archived: [article: ArticleDetail] }>()
const remote = shallowRef<ArticleDetail | null>()
const loading = ref(false)
const error = ref("")
const optionsReady = ref(false)
let active = true
onBeforeUnmount(() => { active = false })

async function findCreated() {
  const { title, slug } = props.submitted
  const expected = trimContent(title)
  if (!expected || !slug) return null
  const q = Array.from(expected).slice(0, 60).join("")
  for (let pageIndex = 0; active; pageIndex++) {
    const page = await props.articles.list({ ...(q.includes("\\") ? {} : { q }), pageModel: { pageIndex, pageSize: 100 } })
    if (!active) return null
    const match = page.items.find(row => row.slug === slug && row.title === expected)
    if (match) {
      const candidate = await props.articles.detail(match.id)
      if (candidate.slug === slug && candidate.title === expected) return candidate
    }
    if (pageIndex + 1 >= page.totalPages) break
  }
  return null
}

async function readBack() {
  if (loading.value || !props.tryBeginRead()) return
  loading.value = true
  optionsReady.value = false
  if (remote.value === null) remote.value = undefined
  error.value = ""
  try {
    const article = props.id === undefined ? await findCreated() : await props.articles.detail(props.id)
    if (!active) return
    if (article && props.rejectedVersion !== undefined && article.version <= props.rejectedVersion) {
      error.value = "尚未读到新版本，请重新读取。"
      return
    }
    if (article && props.id === article.id && article.status === 3) {
      emit("archived", article)
      return
    }
    remote.value = article
    if (article && article.status !== 3 && props.canEdit) {
      try {
        await props.reloadOptions()
        optionsReady.value = true
      } catch (cause) {
        error.value = cause instanceof HttpRequestError && cause.status === 401
          ? "登录已失效，请在另一个标签页登录后返回此页重新读取。"
          : "文章已读回，分类与标签加载失败，请重新读取后再采用此版本。"
      }
    }
  } catch (cause) {
    if (cause instanceof HttpRequestError && cause.status === 401) {
      error.value = "登录已失效，请在另一个标签页登录后返回此页。"
    } else if (cause instanceof HttpRequestError && cause.status === 404) {
      error.value = "文章已不存在，请复制并保留本地草稿。"
    } else {
      error.value = "未能读取服务端文章，请重新读取。"
    }
  } finally {
    loading.value = false
    emit("finished")
  }
}
</script>

<template>
  <section class="grid gap-3 rounded-lg border border-border bg-surface p-5" aria-label="核对文章">
    <p role="alert">{{ conflict ? "文章版本已变化。" : "保存结果未确认。" }}本地草稿仍在，请先读取并核对服务端内容。</p>
    <p class="break-words">上次提交：{{ submitted.title }}（{{ submitted.slug }}）</p>
    <button type="button" class="min-h-11 justify-self-start text-accent" :disabled="loading || busy" @click="readBack">
      {{ loading ? "读取中…" : "读取服务端文章" }}
    </button>
    <p v-if="error" role="alert">{{ error }}</p>
    <template v-if="remote">
      <p v-if="canEdit && !optionsReady && remote.status !== 3" role="status">以下是上次读回的内容，尚不可采用。</p>
      <p class="break-words">服务端 #{{ remote.id }} · 版本 {{ remote.version }}：{{ remote.title }}（{{ remote.slug }}）</p>
      <p v-if="remote.status === 2" class="text-success">已发布。<span v-if="canEdit">再次保存后，修改将直接对读者可见。</span></p>
      <p v-else-if="remote.status === 3">已归档，不能再修改。请自行保留本地草稿。</p>
      <p v-else>草稿，尚未发布。</p>
      <p class="break-words">服务端摘要：{{ remote.digest }}。保存时会根据正文重新生成摘要。</p>
      <p>分类 #{{ remote.articleTypeId }} · 标签 {{ remote.tagIds.join("、") || "无" }}</p>
      <pre class="max-h-64 overflow-auto whitespace-pre-wrap break-words">{{ remote.markdown }}</pre>
      <button v-if="id === undefined" type="button" class="min-h-11 justify-self-start text-accent" :disabled="busy" @click="emit('reconcile', null)">
        不是本次创建的文章，保留为新草稿
      </button>
      <button v-if="!canEdit" class="min-h-11 justify-self-start text-accent" type="button" :disabled="busy" @click="emit('reconcile', remote)">已核对，确认文章已创建</button>
      <p v-if="canEdit && remote.status !== 3">确认后保留本地内容，下一次保存将使用上述版本更新此文章。</p>
      <button v-if="canEdit && remote.status !== 3" class="min-h-11 justify-self-start text-accent" type="button" :disabled="busy || !optionsReady" @click="emit('reconcile', remote)">
        已核对，保留草稿并采用此版本
      </button>
    </template>
    <template v-else-if="remote === null">
      <p>未找到标题与链接名均匹配的文章。上次提交可能仍在处理，请核对后再决定是否重新创建。</p>
      <button class="min-h-11 justify-self-start text-accent" type="button" :disabled="busy" @click="emit('reconcile', null)">
        已核对，允许重新创建
      </button>
    </template>
  </section>
</template>
