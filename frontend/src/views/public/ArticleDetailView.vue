<script setup lang="ts">
import { ArrowLeftIcon, CalendarDaysIcon, EyeIcon } from "@heroicons/vue/24/outline"
import { computed, onMounted, ref, watch } from "vue"
import { RouterLink, useRoute } from "vue-router"
import { MdCatalog, type MdHeadingId } from "md-editor-v3"
import MarkdownRenderer from "@/components/article/MarkdownRenderer.vue"
import ArticleByline from "@/components/article/ArticleByline.vue"
import PublicLayout from "@/layouts/PublicLayout.vue"
import { useApiServices } from "@/request/api-services"
import { HttpRequestError } from "@/request/http-error"
import { createTaxonomy, type Taxonomy, type TaxonomyState } from "@/stores/taxonomy"
import type { ArticleDetail } from "@/types/article"
import { useScrollRestoration } from "@/services/scroll-restoration"
import { currentTheme } from "@/theme/theme"

/** 文章详情加载依赖。 */
export interface ArticleDetailLoader {
  /** 按标识读取一篇文章。 */
  detail(id: number): Promise<ArticleDetail>
}

/** 文章详情加载状态。 */
type DetailState =
  | { readonly kind: "idle" }
  | { readonly kind: "loading" }
  | { readonly kind: "ready"; readonly article: ArticleDetail }
  | { readonly kind: "not-found" }
  | { readonly kind: "error" }

/** 文章详情页可注入依赖。 */
const props = defineProps<{
  /** 测试或预览显式指定的文章标识。 */ readonly articleId?: number
  /** 可替换的文章详情加载器。 */ readonly articleLoader?: ArticleDetailLoader
  /** 可替换的分类状态机。 */ readonly taxonomy?: Taxonomy
}>()
/** 应用级刷新滚动恢复服务。 */
const scrollRestoration = useScrollRestoration()

/** 文章元数据使用的稳定中文日期格式器。 */
const articleDateFormatter = new Intl.DateTimeFormat("zh-CN", { year: "numeric", month: "long", day: "numeric" })
/** 格式化已由 T3 解析的文章日期。 */
const formatArticleDate = (value: string): string => articleDateFormatter.format(new Date(value))

/** 根据显式依赖完整性决定是否读取应用服务容器。 */
const [articleLoader, taxonomy] = (() => {
  if (props.articleLoader !== undefined && props.taxonomy !== undefined) return [props.articleLoader, props.taxonomy] as const
  const services = useApiServices()
  return [
    props.articleLoader ?? services.article,
    props.taxonomy ?? createTaxonomy({ listArticleTypes: () => services.publicTaxonomy.listArticleTypes(), listTags: () => services.publicTaxonomy.listTags() }),
  ] as const
})()
/** 当前路由提供 T9 详情参数，但不修改生产路由。 */
const route = useRoute()
/** 当前文章请求状态。 */
const state = ref<DetailState>({ kind: "idle" })
const catalog = ref<{ editorId: string; visible: boolean; headingId: MdHeadingId }>()
const catalogOffset = ref(0)
onMounted(() => {
  const style = getComputedStyle(document.documentElement)
  catalogOffset.value = (Number.parseFloat(style.getPropertyValue("--layout-nav-height")) || 0)
    + (Number.parseFloat(style.getPropertyValue("--space-6")) || 0)
})
/** taxonomy 独立快照；它缺席或迟到都不阻塞正文。 */
const taxonomyState = ref<TaxonomyState>(taxonomy.state)
/** 请求世代阻止路由快速切换时旧响应覆盖新文章。 */
let requestGeneration = 0
/** 首次文章请求终态只通知一次，不让重试或 taxonomy 重复触发。 */
let initialReadyMarked = false


/** 解析显式测试标识或 T9 路由参数。 */
const requestedArticleId = computed<number | null>(() => {
  if (props.articleId !== undefined) return props.articleId > 0 ? props.articleId : null
  const rawId = route.params["id"]
  if (typeof rawId !== "string" || !/^\d+$/.test(rawId)) return null
  const id = Number(rawId)
  return Number.isSafeInteger(id) && id > 0 ? id : null
})

/** ready 状态中的文章。 */
const article = computed(() => state.value.kind === "ready" ? state.value.article : null)
/** Hero 优先展示已加载文章标题，其他状态使用稳定页面标题。 */
const layoutTitle = computed(() => article.value?.title ?? "文章详情")
/** taxonomy ready 时解析文章分类。 */
const category = computed(() => {
  const currentArticle = article.value
  if (currentArticle === null || taxonomyState.value.kind !== "ready") return undefined
  return taxonomyState.value.articleTypes.find((item) => item.id === currentArticle.articleTypeId)
})
/** taxonomy ready 时按文章顺序解析标签。 */
const tags = computed(() => {
  const currentArticle = article.value
  if (currentArticle === null || taxonomyState.value.kind !== "ready") return []
  const tagIds = new Set(currentArticle.tagIds)
  return taxonomyState.value.tags.filter((tag) => tagIds.has(tag.id))
})
/** 独立加载 taxonomy 并同步最终状态，不参与正文成败。 */
const loadTaxonomy = async (): Promise<void> => {
  await taxonomy.load()
  taxonomyState.value = taxonomy.state
}

/** 加载当前文章并将失败限制在详情页重试范围。 */
const loadArticle = async (): Promise<void> => {
  const articleId = requestedArticleId.value
  const generation = ++requestGeneration
  catalog.value = undefined
  if (articleId === null) {
    state.value = { kind: "not-found" }
    if (!initialReadyMarked) {
      initialReadyMarked = true
      scrollRestoration.markReady()
    }
    return
  }
  state.value = { kind: "loading" }
  try {
    const loadedArticle = await articleLoader.detail(articleId)
    if (generation === requestGeneration) state.value = { kind: "ready", article: loadedArticle }
  } catch (error) {
    if (generation !== requestGeneration) return
    state.value = error instanceof HttpRequestError && error.status === 404 ? { kind: "not-found" } : { kind: "error" }
  }
  if (generation === requestGeneration && !initialReadyMarked) {
    initialReadyMarked = true
    scrollRestoration.markReady()
  }
}

void loadTaxonomy()
watch(requestedArticleId, () => { void loadArticle() }, { immediate: true })
</script>

<template>
  <PublicLayout :title="layoutTitle" content-id="article-content" skip-label="跳到文章正文" reading :data-state="state.kind">
    <section v-if="state.kind === 'idle'" class="blog-card p-8 text-center" role="status">准备加载文章</section>
    <section v-else-if="state.kind === 'loading'" class="flex min-h-64 flex-col items-center justify-center gap-4 text-center" role="status" aria-busy="true"><h1 class="text-2xl font-semibold">文章详情</h1>正在加载文章…</section>
    <section v-else-if="state.kind === 'not-found'" class="blog-card flex min-h-64 flex-col items-center justify-center gap-4 p-8 text-center">
      <h1 class="font-[family-name:var(--font-family-display)] text-[length:var(--font-size-h2)] font-bold leading-[var(--line-height-h2)]">文章未找到</h1>
      <p class="text-text-secondary">这篇文章可能已被移除，或链接不正确。</p>
    </section>
    <section v-else-if="state.kind === 'error'" class="blog-card flex min-h-64 flex-col items-center justify-center gap-4 p-8 text-center" role="alert">
      <h1 class="font-[family-name:var(--font-family-display)] text-[length:var(--font-size-h2)] font-bold leading-[var(--line-height-h2)]">文章暂时无法加载</h1>
      <p class="text-text-secondary">请检查网络后重试，当前页面不会丢失导航上下文。</p>
      <button type="button" class="min-h-11 rounded-[var(--radius-control)] bg-accent px-6 font-semibold text-canvas hover:bg-accent-hover active:scale-[0.98]" @click="loadArticle">重新加载</button>
    </section>
    <div v-else-if="state.kind === 'ready'" class="article-reading-layout" :class="{ 'article-reading-layout--catalog': catalog?.visible }">
      <article class="article-detail min-w-0">
      <MarkdownRenderer :markdown="state.article.markdown" :document-title="state.article.title" reading @catalog="(editorId, visible, headingId) => catalog = { editorId, visible, headingId }">
        <template #header>
          <header class="article-heading">
            <nav class="mb-6 flex items-center gap-3 text-sm text-text-secondary" aria-label="文章位置">
              <RouterLink to="/#home-results" class="inline-flex min-h-11 items-center gap-2 hover:text-accent"><ArrowLeftIcon class="size-4" aria-hidden="true" />文章列表</RouterLink>
              <span aria-hidden="true">/</span>
              <RouterLink v-if="category" :to="{ path: '/', query: { articleTypeId: String(category.id) }, hash: '#home-results' }" class="inline-flex min-h-11 items-center hover:text-accent">{{ category.name }}</RouterLink>
              <span v-else>未分类</span>
            </nav>
            <h1 class="article-title">{{ state.article.title }}</h1>
            <div class="mt-5 flex flex-wrap items-center gap-x-5 gap-y-2 text-sm text-text-secondary">
              <ArticleByline :author="state.article.author" />
              <span class="inline-flex items-center gap-2"><CalendarDaysIcon class="size-4" aria-hidden="true" /><time :datetime="state.article.createdAt">{{ formatArticleDate(state.article.createdAt) }}</time></span>
              <span class="inline-flex items-center gap-2"><EyeIcon class="size-4" aria-hidden="true" />{{ state.article.visited }} 次阅读</span>
              <span v-if="state.article.updatedAt && formatArticleDate(state.article.updatedAt) !== formatArticleDate(state.article.createdAt)">更新于 {{ formatArticleDate(state.article.updatedAt) }}</span>
            </div>
            <nav v-if="tags.length" class="mt-3 flex flex-wrap gap-x-4" aria-label="文章标签">
              <RouterLink v-for="tag in tags" :key="tag.id" :to="{ path: '/', query: { tagId: String(tag.id) }, hash: '#home-results' }" class="inline-flex min-h-11 items-center text-sm text-text-secondary hover:text-accent"># {{ tag.name }}</RouterLink>
            </nav>
          </header>
        </template>
        <template #footer>
          <footer class="mt-12 border-t border-border-subtle pt-6">
            <RouterLink to="/#home-results" class="inline-flex min-h-11 items-center gap-2 text-sm text-text-secondary hover:text-accent"><ArrowLeftIcon class="size-4" aria-hidden="true" />返回文章列表</RouterLink>
          </footer>
        </template>
      </MarkdownRenderer>
      </article>
      <aside v-if="catalog?.visible" class="article-catalog" aria-label="文章目录">
        <div class="article-catalog-panel" data-testid="article-catalog-panel">
          <p class="mb-4 text-sm font-semibold text-text-secondary">目录</p>
          <MdCatalog :editor-id="catalog.editorId" :md-heading-id="catalog.headingId" scroll-element="html" :scroll-element-offset-top="catalogOffset" :offset-top="catalogOffset + 1" :theme="currentTheme === 'night' ? 'dark' : 'light'" />
        </div>
      </aside>
    </div>
  </PublicLayout>
</template>

<style scoped>
.article-reading-layout { max-width: var(--layout-reading-measure); margin-inline: auto; }
.article-reading-layout--catalog { display: grid; grid-template-columns: minmax(0, var(--layout-reading-measure)) 14rem; gap: var(--space-12); max-width: calc(var(--layout-reading-measure) + 14rem + var(--space-12)); }
.article-catalog { min-width: 0; }
.article-catalog-panel { position: fixed; top: calc(var(--layout-nav-height) + var(--space-6)); bottom: var(--space-24); width: 14rem; overflow: auto; overscroll-behavior: contain; border-left: 1px solid var(--color-border-subtle); padding-left: var(--space-6); }
.article-heading { margin-bottom: var(--space-10); padding-bottom: var(--space-8); border-bottom: 1px solid var(--color-border-subtle); }
.article-title { text-wrap: balance; overflow-wrap: anywhere; font-family: var(--font-family-display); font-size: clamp(2rem, 2.8vw, 2.75rem); font-weight: 700; line-height: 1.35; }
.article-heading a, footer a { color: var(--color-text-secondary); }
.article-heading a:hover, footer a:hover { color: var(--color-accent); }
</style>
