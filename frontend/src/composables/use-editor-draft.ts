import { computed, reactive, ref } from "vue"
import type { ArticleCreateRequest, ArticleDetail, ArticlePatchRequest } from "@/types/article"
import { pinyin } from "pinyin-pro"
import { trimContent } from "@/utils/content-text"
/** 根据标题生成可用于文章地址的简短名称；中文标题片段转换为拼音且允许作者覆盖。 */
export function generateArticleSlug(title: string): string {
  const transliterated = title.replace(/[\u3400-\u9fff]+/g, (segment) => pinyin(segment, { toneType: "none" }))
  const normalized = transliterated.normalize("NFKD").toLowerCase().replace(/[\u0300-\u036f]/g, "")
  const generated = normalized.replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 160).replace(/-+$/g, "")
  return generated || (title.trim() === "" ? "" : "new-article")
}

/** 编辑器草稿输入。 */
export type EditorDraft = {
  /** 标题。 */ readonly title: string
  /** 文章链接名；服务端字段仍使用 slug。 */ readonly slug: string
  /** Markdown 正文。 */ readonly markdown: string
  /** 分类标识。 */ readonly articleTypeId: number
  /** 标签标识。 */ readonly tagIds: readonly number[]
}

/** 从 Markdown 行结构生成纯文本摘要，不解析 HTML。 */
export function digestMarkdown(markdown: string, limit = 160): string {
  const text = markdown.split("\n")
    .filter((line) => !line.trimStart().startsWith("```"))
    .map((line) => line.replace(/^\s{0,3}(?:#{1,6}|>|[-+*]|\d+[.)])\s+/, "").replace(/!\[[^\]]*\]\([^)]*\)/g, "").replace(/\[([^\]]+)\]\([^)]*\)/g, "$1").replace(/[*_`~]/g, "").trim())
    .filter(Boolean).join(" ").replace(/\p{Cc}/gu, " ").trim()
  return Array.from(text).slice(0, limit).join("")
}

/** 移除 Markdown 图片语法中的 data URL，保证草稿不会持久化 Base64。 */
export function purgeDataImages(markdown: string): string {
  return markdown.replace(/!\[[^\]]*\]\(\s*data:[^)]+\)/gi, "")
}

export function useEditorDraft() {
  const emptyDraft = (): EditorDraft => ({ title: "", slug: "", markdown: "", articleTypeId: 0, tagIds: [] })
  /** 当前草稿。 */ const draft = ref<EditorDraft>(emptyDraft())
  /** 最近保存快照。 */ const saved = ref<EditorDraft>({ ...draft.value })
  /** 编辑器是否正在保存。 */ const saving = ref(false)
  /** 当前服务端文章版本；创建模式尚无版本。 */ const version = ref<number | undefined>(undefined)
  const publication = ref<Pick<ArticleDetail, "status" | "digest">>()
  /** 新建文章的链接名是否已被作者手动覆盖。 */ const slugCustomized = ref(false)
  /** 草稿是否变化。 */ const dirty = computed(() => JSON.stringify(draft.value) !== JSON.stringify(saved.value))
  /** 将服务端文章精确映射到编辑草稿和并发版本。 */
  const acceptSnapshot = (article: ArticleDetail): void => {
    saved.value = { title: article.title, slug: article.slug, markdown: article.markdown, articleTypeId: article.articleTypeId, tagIds: [...article.tagIds] }
    version.value = article.version
    publication.value = { status: article.status, digest: article.digest }
  }
  const load = (article: ArticleDetail): void => {
    acceptSnapshot(article)
    draft.value = saved.value
    slugCustomized.value = true
  }
  /** 更新标题；新建文章尚未手动修改链接名时同步自动生成。 */
  const updateTitle = (title: string): void => { draft.value = { ...draft.value, title, slug: slugCustomized.value ? draft.value.slug : generateArticleSlug(title) } }
  /** 更新文章链接名并切换为手动覆盖模式。 */
  const updateSlug = (slug: string): void => { slugCustomized.value = true; draft.value = { ...draft.value, slug } }
  /** 更新当前草稿。 */
  const update = (next: EditorDraft): void => { draft.value = next }
  const toCreate = (status: ArticleCreateRequest["status"] = 1): ArticleCreateRequest => ({ ...fields(), status })
  /** 生成服务端局部更新字段，并在持久化边界清除 Base64 图片。 */
  const fields = () => {
    const markdown = purgeDataImages(draft.value.markdown)
    const title = trimContent(draft.value.title)
    const digest = digestMarkdown(markdown) || title
    return { title, slug: draft.value.slug, markdown, digest, articleTypeId: draft.value.articleTypeId, tagIds: [...draft.value.tagIds] }
  }
  const toPatch = (): ArticlePatchRequest => fields()
  let submitted: EditorDraft | undefined
  const finishSave = (article: ArticleDetail): void => {
    acceptSnapshot(article)
    if (submitted) {
      const current = draft.value
      draft.value = {
        title: current.title === submitted.title ? article.title : current.title,
        slug: current.slug === submitted.slug ? article.slug : current.slug,
        markdown: current.markdown === submitted.markdown ? article.markdown : current.markdown,
        articleTypeId: current.articleTypeId === submitted.articleTypeId ? article.articleTypeId : current.articleTypeId,
        tagIds: JSON.stringify(current.tagIds) === JSON.stringify(submitted.tagIds) ? saved.value.tagIds : current.tagIds,
      }
    }
    submitted = undefined
    saving.value = false
  }
  /** 标记保存开始并阻止重复提交。 */
  const beginSave = (): boolean => {
    if (saving.value) return false
    submitted = draft.value
    saving.value = true
    return true
  }
  /** 标记保存失败并保留草稿。 */
  const failSave = (): void => { submitted = undefined; saving.value = false }
  return reactive({ draft, version, publication, saving, dirty, load, acceptSnapshot, updateTitle, updateSlug, update, toCreate, toPatch, beginSave, finishSave, failSave })
}
