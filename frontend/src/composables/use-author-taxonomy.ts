import { computed, onBeforeUnmount, ref, shallowRef } from "vue"
import { HttpRequestError } from "@/request/http-error"
import type { AuthorTag } from "@/services/author-contracts"
import type { AuthorRuntime } from "@/services/author-runtime"
import { outcomeUnknown, TAXONOMY_MUTATION_DOMAIN } from "@/services/mutation-guard"
import { useAuthorDictionary, type DictionaryKind } from "@/composables/author-dictionary"
import { useUiStore } from "@/stores/ui"
import { trimContent } from "@/utils/content-text"

type Target = Pick<AuthorTag, "id" | "name" | "version">
type Action =
  | { readonly type: "create"; readonly kind: DictionaryKind }
  | { readonly type: "update" | "delete"; readonly kind: DictionaryKind; readonly target: Target }
type Conflict = { item: Action; status: number | undefined; uncertain: boolean; unauthenticated?: boolean }

type Selection = {
  readonly busy: () => boolean
  readonly select: (kind: DictionaryKind, id: number) => void
  readonly remove: (kind: DictionaryKind, id: number) => void
}

const labels = { articleType: "分类", tag: "标签" }
const verbs = { create: "创建", update: "修改", delete: "删除" }

export function useAuthorTaxonomy(runtime: AuthorRuntime, selection?: Selection) {
  const api = runtime.taxonomy
  const ui = useUiStore()
  const dictionary = useAuthorDictionary(runtime)
  const { articleTypes, tags, load, refresh } = dictionary
  const optionsOnly = computed(() => !runtime.access.taxonomy || !!dictionary.options.value)
  const action = shallowRef<Action>()
  const pending = ref(false)
  const readingArticle = ref(false)
  const writing = ref(false)
  const unconfirmed = { articleType: "", tag: "" }
  const failedRead = shallowRef<Conflict & { readonly submittedName: string }>()
  const checking = shallowRef<Conflict>()
  const unresolved = computed(() => checking.value ?? failedRead.value)
  const articleBusy = computed(() => readingArticle.value || !!selection?.busy())
  const locked = computed(() => !runtime.access.taxonomy || articleBusy.value || pending.value || !!failedRead.value)
  const applying = computed(() => pending.value && !checking.value)
  const selectionLocked = computed(() => articleBusy.value || applying.value)
  const name = ref("")
  const trimmed = computed(() => trimContent(name.value))
  const tooLong = computed(() => Array.from(trimmed.value).length > 60)
  const control = computed(() => /\p{Cc}/u.test(trimmed.value))
  const invalid = computed(() => !trimmed.value || tooLong.value || control.value ||
    (action.value?.type === "update" && trimmed.value === action.value.target.name))
  const directDelete = (item: Action) => selection && item.kind === "tag" && item.type === "delete"
  const dialog = computed(() => action.value && !directDelete(action.value) ? action.value : undefined)
  let active = true
  onBeforeUnmount(() => { active = false })

  function open(item: Action) {
    if (locked.value) return
    action.value = item
    name.value = item.type === "update" ? item.target.name : unconfirmed[item.kind]
    if (directDelete(item)) void submit()
  }

  function close() {
    if (pending.value) return
    const item = action.value
    if (item?.type === "create" && item.kind === "articleType") selection?.select("articleType", 0)
    action.value = undefined
  }

  async function write(item: Action, value: string) {
    const category = item.kind === "articleType"
    if (item.type === "create") {
      return category
        ? api.createArticleType({ name: value, image: null, menu: Math.min(articleTypes.value.length + 1, 32767) })
        : api.createTag(value)
    }
    const { id, version } = item.target
    if (item.type === "delete") {
      if (category) await api.deleteArticleType({ id, version })
      else await api.deleteTag({ id, version })
      return undefined
    }
    const request = { id, version, changes: { name: value } }
    return category ? api.updateArticleType(request) : api.updateTag(request)
  }

  async function reconcileConflict({ item, status, uncertain }: Conflict) {
    action.value = undefined
    checking.value = { item, status, uncertain }
    const { kind } = item
    const label = labels[kind]
    const submittedName = item.type === "create" ? unconfirmed[kind] : item.target.name
    let latest: AuthorTag | undefined
    try {
      if (!optionsOnly.value) await refresh(kind)
      if (!active) return
      // 降权后只核对文章还能否选用原 ID，不推断字典写入结果或重开修改框。
      if (optionsOnly.value) {
        if (!selection || item.type === "create") return
        const rows = await dictionary.refreshOptions(kind)
        failedRead.value = rows.some(row => row.id === item.target.id)
          ? undefined : { item, status, uncertain, submittedName }
        return
      }
      if (item.type !== "create") latest = await dictionary.resolve(kind, item.target, status === 412)
    } catch (error) {
      if (!active) return
      failedRead.value = {
        item, status, uncertain, submittedName,
        unauthenticated: error instanceof HttpRequestError && error.status === 401,
      }
      ui.showToast("error", `${label}状态刷新失败`, `无法获取${label}最新状态`)
      return
    }
    if (!active) return
    failedRead.value = undefined
    if (uncertain) {
      if (item.type !== "create" && !latest) selection?.remove(kind, item.target.id)
      const suffix = item.type === "create" ? `：“${unconfirmed[kind]}”` : ""
      ui.showToast("warning", `${verbFor(item)}结果未确认${suffix}`, "已重新读取字典，请核对当前结果后再操作")
      return
    }
    if (item.type === "create") return
    if (!latest) {
      selection?.remove(kind, item.target.id)
      ui.showToast("info", `${label}状态已更新`, `该${label}已不存在`)
      return
    }
    if (status === 428) {
      ui.showToast("error", `${verbs[item.type]}${label}失败`, "请求缺少版本条件，请重新确认")
      return
    }
    if (item.type === "update") {
      name.value = latest.name
      action.value = { ...item, target: latest }
    }
    let message = "请再次确认删除"
    if (item.type === "update") message = "请确认最新名称后再保存"
    else if (directDelete(item)) message = "请再次点击删除"
    ui.showToast("warning", `${label}版本已更新`, `${label}已发生变化，${message}`)
  }

  async function retryRead() {
    if ((!selection && !runtime.access.taxonomy) || articleBusy.value || pending.value || !failedRead.value) return
    pending.value = true
    try {
      await reconcileConflict(failedRead.value)
    } finally {
      pending.value = false
      checking.value = undefined
    }
  }

  async function submit() {
    const item = action.value
    if (!item || locked.value || (item.type !== "delete" && invalid.value)) return
    const value = trimmed.value
    const { kind, type } = item
    const label = labels[kind]
    const verb = verbs[type]
    pending.value = true
    writing.value = true
    try {
      const result = await runtime.guard.execute(TAXONOMY_MUTATION_DOMAIN, () => write(item, value))
      writing.value = false
      if (!active) return
      if (!result.ok) {
        ui.showToast("error", `${verb}${label}被阻止`, result.error.reason)
        return
      }
      action.value = undefined
      if (type === "create") unconfirmed[kind] = ""
      let refreshed = true
      if (type !== "update") {
        try {
          await refresh(kind)
        } catch {
          refreshed = false
        }
      }
      if (!active) return
      const saved = result.value
      if (saved) {
        dictionary.merge(saved)
        if (type === "create") selection?.select(kind, saved.id)
      } else if (item.type === "delete") {
        const { id } = item.target
        dictionary.remove(kind, id)
        selection?.remove(kind, id)
      }
      const title = selection ? `${label}已${verb}` : "分类字典已更新"
      if (refreshed) ui.showToast("success", title)
      else ui.showToast("warning", title, `${label}列表刷新失败，已保留本次操作结果`)
    } catch (error) {
      writing.value = false
      if (!active) return
      const status = error instanceof HttpRequestError ? error.status : undefined
      const uncertain = outcomeUnknown(error)
      if (uncertain && type === "create") unconfirmed[kind] = value
      if (uncertain || (item.type !== "create" && (status === 404 || status === 412 || status === 428))) {
        await reconcileConflict({ item, status, uncertain })
        return
      }
      let reason = `${label}服务请求失败，请重试`
      if (status === 403) reason = `没有${verb}${label}的权限`
      if (status === 409) reason = type === "delete" ? `该${label}仍被文章引用，无法删除` : `${label}名称已存在`
      ui.showToast("error", `${verb}${label}失败`, reason)
    } finally {
      pending.value = false
      checking.value = undefined
      if (directDelete(item)) action.value = undefined
    }
  }

  return { articleTypes, tags, options: dictionary.options, load, dialog, pending, readingArticle, articleBusy, writing, applying, selectionLocked,
    locked, failedRead, unresolved, retryRead, name, invalid, tooLong, control, open, close, submit }
}

function verbFor(item: Action) {
  return verbs[item.type] + labels[item.kind]
}
