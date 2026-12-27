<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from "vue"
import SaveRecovery from "@/components/editor/SaveRecovery.vue"
import { outcomeUnknown } from "@/services/mutation-guard"
import type { ArticleDetail } from "@/types/article"
import { useRoute, useRouter } from "vue-router"
import ArticleSettings from "@/components/editor/ArticleSettings.vue"
import RichMarkdownEditor from "@/components/editor/RichMarkdownEditor.vue"
import TaxonomyDialog from "@/components/editor/TaxonomyDialog.vue"
import MarkdownRenderer from "@/components/article/MarkdownRenderer.vue"
import AppToast from "@/components/shared/AppToast.vue"
import { useAuthorTaxonomy } from "@/composables/use-author-taxonomy"
import { HttpRequestError } from "@/request/http-error"
import { parseLegacyArticleId } from "@/router/query"
import type { AuthorRuntime } from "@/services/author-runtime"
import { createImageLifecycle } from "@/services/image-lifecycle"
import { purgeDataImages, useEditorDraft, type EditorDraft } from "@/composables/use-editor-draft"
import { useWriteNavigation } from "@/composables/use-write-navigation"
import { useUiStore } from "@/stores/ui"

const props = defineProps<{ readonly runtime: AuthorRuntime }>()
const emit = defineEmits<{ created: [id: number]; newDraft: [] }>()
const runtime = props.runtime
const draftStore = useEditorDraft()
const ui = useUiStore()
const router = useRouter()
const param = useRoute().params["id"]
const articleId = ref(param === undefined ? undefined : parseLegacyArticleId(param))
const initialization = ref<"loading" | "ready" | "error">("loading")
const createdWithoutEditor = ref(false)
const readOnly = computed(() => createdWithoutEditor.value || draftStore.publication?.status === 3)
function reportCleanupFailure() {
  ui.showToast("error", "图片取消失败", "临时图片将由服务端过期清理")
}
const images = createImageLifecycle(runtime.articles, runtime.guard, reportCleanupFailure)
const handoff = ref(false)
const taxonomy = useAuthorTaxonomy(runtime, {
  busy: () => draftStore.saving || handoff.value,
  select(kind, id) {
    const draft = draftStore.draft
    if (kind === "articleType") draftStore.update({ ...draft, articleTypeId: id })
    else if (!draft.tagIds.includes(id)) draftStore.update({ ...draft, tagIds: [...draft.tagIds, id] })
  },
  remove(kind, id) {
    const draft = draftStore.draft
    if (kind === "tag") draftStore.update({ ...draft, tagIds: draft.tagIds.filter(tag => tag !== id) })
    else if (draft.articleTypeId === id) draftStore.update({ ...draft, articleTypeId: 0 })
  },
})
const { articleTypes, tags, open, pending, locked, selectionLocked } = taxonomy
const options = computed(() => taxonomy.options.value ?? (!runtime.access.taxonomy
  ? { articleTypes: articleTypes.value, tags: tags.value } : undefined))
const unavailableTagIds = computed(() => draftStore.draft.tagIds.filter(id =>
  !(options.value?.tags ?? tags.value).some(tag => tag.id === id)))
const missingCategory = computed(() => draftStore.draft.articleTypeId > 0 &&
  !(options.value?.articleTypes ?? articleTypes.value).some(category => category.id === draftStore.draft.articleTypeId))
let active = true
const uploading = ref(false)
const recovery = shallowRef<{
  submitted: EditorDraft
  id: number | undefined
  conflict: boolean
  rejectedVersion: number | undefined
  imageIds: readonly string[]
  markdown: string
}>()
const retryEdit = ref<number>()
const routingBusy = computed(() => handoff.value || taxonomy.writing.value || uploading.value || draftStore.saving)
const refreshing = taxonomy.readingArticle
const unresolvedSelection = computed(() => {
  const item = taxonomy.unresolved.value?.item
  if (!item || item.type === "create") return false
  return item.kind === "tag" ? draftStore.draft.tagIds.includes(item.target.id) : draftStore.draft.articleTypeId === item.target.id
})
watch(() => runtime.access.taxonomy, manageable => {
  if (!manageable && unresolvedSelection.value) void taxonomy.retryRead()
})
const saveLocked = computed(() => draftStore.saving || uploading.value || !!recovery.value ||
  handoff.value || taxonomy.applying.value || unresolvedSelection.value || missingCategory.value ||
  unavailableTagIds.value.length > 0 || readOnly.value || initialization.value !== "ready")
useWriteNavigation(() => draftStore.saving || taxonomy.writing.value || uploading.value, () => { void cleanup() })

function tryBeginRead() {
  if (!active || pending.value || uploading.value || refreshing.value || (!options.value && taxonomy.dialog.value)) return false
  refreshing.value = true
  return true
}

function canUpload() {
  if (!active || readOnly.value || !runtime.access.upload) return false
  if (!refreshing.value) return true
  ui.showToast("info", "正在核对文章", "请等待读取结束后再上传图片")
  return false
}

function acceptReadBack(article: ArticleDetail) {
  const original = recovery.value
  if (original && !original.conflict && article.markdown === original.markdown) images.commit(original.imageIds)
  draftStore.acceptSnapshot(article)
  recovery.value = undefined
}

async function enterEdit(id: number) {
  articleId.value = id
  // 创建结果不是管理读取授权。缺少读取或编辑权限时停在当前快照，避免再次创建。
  if (!runtime.access.edit) {
    createdWithoutEditor.value = true
    return
  }
  if (routingBusy.value) {
    retryEdit.value = id
    return
  }
  handoff.value = true
  const path = `/author/articles/${id}/edit`
  const keepDraft = router.beforeResolve(to => to.path === path)
  emit("created", id)
  try {
    if (await router.push(path)) retryEdit.value = id
    else retryEdit.value = undefined
  } catch {
    retryEdit.value = id
  } finally {
    keepDraft()
    handoff.value = false
  }
}

async function reconcile(article: ArticleDetail | null) {
  const original = recovery.value
  if (!original || pending.value || uploading.value || refreshing.value) return
  if (!article) {
    recovery.value = undefined
    return
  }
  acceptReadBack(article)
  if (articleId.value === undefined) await enterEdit(article.id)
}

async function initialize() {
  if (articleId.value === null || (articleId.value !== undefined && !Number.isSafeInteger(articleId.value))) {
    articleId.value = null
    initialization.value = "error"
    return
  }
  initialization.value = "loading"
  try {
    const article = articleId.value === undefined ? undefined : await runtime.articles.detail(articleId.value)
    if (!active) return
    if (article?.status !== 3) await taxonomy.load()
    if (!active) return
    if (article) draftStore.load(article)
    initialization.value = "ready"
  } catch (cause) {
    if (!active) return
    initialization.value = "error"
    ui.showToast("error", "写作台加载失败", cause instanceof HttpRequestError && cause.status === 403
      ? "没有读取文章或编辑选项的权限" : "请重试载入草稿与分类")
  }
}

async function cleanup() {
  if (!await images.cancel()) reportCleanupFailure()
}

onMounted(initialize)
onBeforeUnmount(() => {
  active = false
  if (!draftStore.saving) void cleanup()
})

function reportSaveError(error: unknown) {
  switch (error instanceof HttpRequestError ? error.status : undefined) {
    case 403: return ui.showToast("error", "保存未授权", "当前作者身份没有保存权限")
    case 404: return ui.showToast("error", "文章不存在", "请重新载入文章后重试")
    case 409: return ui.showToast("error", "文章保存冲突", "请检查标题或文章链接名是否已经被使用")
    case 428: return ui.showToast("error", "文章版本缺失", "请重新载入文章后再保存")
    default: return ui.showToast("error", "保存失败", "草稿仍在，请重试保存")
  }
}

async function save(publish = false) {
  const id = articleId.value
  if (id === null || saveLocked.value || (publish && id !== undefined)) return
  if (draftStore.draft.articleTypeId <= 0) {
    ui.showToast("warning", "文章尚未保存", "请选择文章分类")
    return
  }
  const version = draftStore.version
  if (id !== undefined && version === undefined) {
    ui.showToast("error", "文章版本缺失", "请重新载入文章后再保存")
    return
  }
  if (!draftStore.beginSave()) return
  const submitted = draftStore.draft
  const submittedImages = images.snapshot()
  let result
  try {
    result = await runtime.guard.execute(id !== undefined ? "edit" : publish ? "createPublished" : "create", () =>
      id !== undefined && version !== undefined
        ? runtime.articles.update({ id, version, changes: draftStore.toPatch() })
        : runtime.articles.create(draftStore.toCreate(publish ? 2 : 1)),
    )
  } catch (error) {
    const conflict = error instanceof HttpRequestError && error.status === 412
    if (active && (conflict || outcomeUnknown(error))) {
      recovery.value = { submitted, id, conflict, rejectedVersion: conflict ? version : undefined,
        imageIds: submittedImages, markdown: purgeDataImages(submitted.markdown) }
    }
    else if (active) reportSaveError(error)
  }
  if (!result?.ok) {
    if (active && result) ui.showToast("error", "保存被阻止", result.error.reason)
    draftStore.failSave()
    if (!active) await cleanup()
    else if ((!recovery.value || recovery.value.conflict) && !await images.cancelSave(submittedImages)) reportCleanupFailure()
    return
  }
  images.commit(submittedImages)
  if (!active) {
    await cleanup()
    return
  }
  draftStore.finishSave(result.value)
  if (id === undefined) await enterEdit(result.value.id)
  if (active) ui.showToast("success", "文章已保存", draftStore.dirty ? "保存期间的修改尚未提交" : undefined)
}
</script>

<template>
  <div class="grid gap-6">
    <AppToast />
    <header class="flex items-center justify-between">
      <div>
        <p class="text-sm text-text-secondary">受保护的作者工作区</p>
        <h1 class="font-display text-3xl font-bold">{{ articleId === undefined ? "新建文章" : createdWithoutEditor ? "文章已创建" : readOnly ? "已归档文章" : "编辑文章" }}</h1>
      </div>
      <div v-if="createdWithoutEditor" class="flex items-center gap-4">
        <RouterLink v-if="runtime.access.read" :to="`/author/articles/${articleId}`" class="py-3 text-accent hover:underline">查看文章</RouterLink>
        <button type="button" class="min-h-11 rounded-lg bg-accent-soft px-4 font-semibold text-accent hover:bg-surface-hover" @click="emit('newDraft')">继续新建</button>
      </div>
      <div v-else-if="!readOnly" class="flex gap-3">
      <button v-if="articleId === undefined && runtime.access.publish" type="button"
        class="min-h-11 rounded-lg bg-accent-soft px-5 font-semibold text-accent hover:bg-surface-hover disabled:opacity-60"
        :disabled="saveLocked" @click="save(true)">创建并发布</button>
      <button
        type="button" data-testid="save-article"
        class="min-w-28 rounded-lg bg-accent px-5 py-3 font-semibold text-canvas disabled:opacity-60"
        :disabled="saveLocked"
        :aria-busy="draftStore.saving" @click="save()"
      >{{ draftStore.saving ? "保存中…" : articleId === undefined ? "保存草稿" : "保存文章" }}</button>
      </div>
    </header>
    <TaxonomyDialog v-if="!readOnly && (!options || unresolvedSelection)" :taxonomy="taxonomy" editor />
    <button v-if="retryEdit" type="button" class="min-h-11 text-accent" :disabled="routingBusy" @click="enterEdit(retryEdit)">
      文章已保存，重新进入编辑地址
    </button>
    <section v-if="recovery && !runtime.access.read" class="rounded-lg border border-border bg-surface p-5">
      <p role="alert">创建结果未确认。当前账号不能查看管理文章，请联系有读取权限的人员核对文章是否已创建。再次提交可能重复创建。</p>
      <button type="button" class="min-h-11 text-accent hover:underline" @click="recovery = undefined">已核对未创建，允许重新提交</button>
    </section>
    <SaveRecovery
      v-else-if="recovery" :submitted="recovery.submitted" :id="recovery.id" :conflict="recovery.conflict"
      :can-edit="runtime.access.edit"
      :rejected-version="recovery.rejectedVersion" :articles="runtime.articles"
      :busy="pending || uploading || refreshing || (!options && !!taxonomy.dialog.value)"
      :try-begin-read="tryBeginRead" :reload-options="taxonomy.load"
      @finished="refreshing = false" @archived="acceptReadBack" @reconcile="reconcile"
    />
    <p v-if="initialization === 'loading'" role="status" class="rounded-[var(--radius-card)] border border-border bg-surface p-6">正在载入写作台…</p>
    <section v-else-if="initialization === 'error'" role="alert" class="rounded-[var(--radius-card)] border border-error bg-error-soft p-6">
      <h2 class="font-semibold text-error">写作台加载失败</h2>
      <p v-if="articleId === null">文章标识无效</p>
      <template v-else>
        <p class="mt-2 text-sm text-text-secondary">草稿与分类尚未载入，请重试。</p>
        <button data-testid="retry-editor-init" class="mt-4 rounded-lg bg-accent px-4 py-3 font-semibold text-canvas" @click="initialize">重新载入</button>
      </template>
    </section>
    <template v-else>
      <section v-if="draftStore.publication" class="grid gap-1 break-words rounded-lg border border-border bg-surface p-4" aria-label="当前文章状态">
        <p v-if="draftStore.publication.status === 3">已归档，不能再修改。</p>
        <p v-else-if="draftStore.publication.status === 2" class="text-success">已发布。<span v-if="!readOnly">再次保存后，修改将直接对读者可见。</span></p>
        <p v-else>草稿，尚未发布。</p>
        <p>当前摘要：{{ draftStore.publication.digest }}</p>
        <p v-if="createdWithoutEditor">文章 #{{ articleId }} 已保存。当前账号不能继续编辑该文章。<span v-if="draftStore.dirty">请复制保留尚未提交的修改。</span></p>
        <p v-else-if="!readOnly">保存时会根据正文重新生成摘要。</p>
      </section>
      <section v-if="readOnly" class="grid gap-3">
        <h2>本地正文（只读，可复制）</h2>
        <p>{{ draftStore.draft.title }} · {{ draftStore.draft.slug }}</p>
        <textarea readonly rows="8" aria-label="只读正文" :value="draftStore.draft.markdown" class="w-full rounded-lg border border-border bg-surface p-3" />
      </section>
      <template v-else>
      <p v-if="missingCategory" role="alert">原分类不在当前列表中，请重新选择分类后保存。</p>
      <div v-if="unavailableTagIds.length" role="alert" class="rounded-lg border border-border p-4">
        以下已选标签不在当前列表中，请核对后决定是否移除。
        <button
          v-for="id in unavailableTagIds" :key="id" type="button" class="min-h-11 px-3 text-accent"
          :disabled="selectionLocked"
          @click="draftStore.update({ ...draftStore.draft, tagIds: draftStore.draft.tagIds.filter(tag => tag !== id) })"
        >移除标签 #{{ id }}</button>
      </div>
      <ArticleSettings
        :title="draftStore.draft.title"
        :slug="draftStore.draft.slug"
        :article-type-id="draftStore.draft.articleTypeId"
        :tag-ids="draftStore.draft.tagIds"
        :article-types="articleTypes"
        :tags="tags"
        :options="options"
        :disabled="selectionLocked"
        :writes-disabled="locked"
        @update:title="draftStore.updateTitle($event)"
        @update:slug="draftStore.updateSlug($event)"
        @update:article-type-id="!selectionLocked && draftStore.update({ ...draftStore.draft, articleTypeId: $event })"
        @update:tag-ids="!selectionLocked && draftStore.update({ ...draftStore.draft, tagIds: $event })"
        @request-create-article-type="open({ type: 'create', kind: 'articleType' })"
        @request-update-article-type="open({ type: 'update', kind: 'articleType', target: $event })"
        @request-delete-article-type="open({ type: 'delete', kind: 'articleType', target: $event })"
        @request-create-tag="open({ type: 'create', kind: 'tag' })"
        @request-update-tag="open({ type: 'update', kind: 'tag', target: $event })"
        @request-delete-tag="open({ type: 'delete', kind: 'tag', target: $event })"
      />
      <RichMarkdownEditor
        :model-value="draftStore.draft.markdown" :images="images"
        :can-upload="canUpload"
        @uploading="uploading = $event"
        @update:model-value="draftStore.update({ ...draftStore.draft, markdown: $event })"
        @upload-failure="ui.showToast('error', '图片上传失败', '正文未发生变化')"
      />
      </template>
      <section class="rounded-[var(--radius-card)] border border-border bg-surface p-6">
        <h2 class="mb-4 text-lg font-semibold">安全预览</h2>
        <MarkdownRenderer :markdown="draftStore.draft.markdown" />
      </section>
    </template>
  </div>
</template>
