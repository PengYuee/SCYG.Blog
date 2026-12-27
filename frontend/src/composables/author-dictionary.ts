import { onBeforeUnmount, shallowRef } from "vue"
import { HttpRequestError } from "@/request/http-error"
import type { AuthorRuntime } from "@/services/author-runtime"
import type { AuthorArticleType, AuthorTag } from "@/services/author-contracts"
import type { TaxonomyOption } from "@/request/generated"

type Entry = AuthorTag | AuthorArticleType
export type DictionaryKind = "articleType" | "tag"

function ordered<T extends Entry>(previous: readonly T[], rows: readonly T[]) {
  const known = new Map(previous.map(row => [row.id, row]))
  const result = new Map<number, T>()
  for (const row of rows) {
    const existing = result.get(row.id) ?? known.get(row.id)
    result.set(row.id, existing && existing.version > row.version ? existing : row)
  }
  return [...result.values()]
}

function upsert<T extends Entry>(list: readonly T[], saved: T) {
  if (!list.some(row => row.id === saved.id)) return [saved, ...list]
  return list.map(row => row.id === saved.id && row.version < saved.version ? saved : row)
}

function isCategory(item: Entry): item is AuthorArticleType {
  return "menu" in item
}

export type EditorOptions = {
  readonly articleTypes: readonly TaxonomyOption[]
  readonly tags: readonly TaxonomyOption[]
}

export function useAuthorDictionary(runtime: AuthorRuntime) {
  const api = runtime.taxonomy
  const options = shallowRef<EditorOptions>()
  const articleTypes = shallowRef<readonly AuthorArticleType[]>([])
  const tags = shallowRef<readonly AuthorTag[]>([])
  let loading: AbortController | undefined
  const controller = new AbortController()
  const { signal } = controller
  onBeforeUnmount(() => {
    controller.abort()
    loading?.abort()
  })

  async function load() {
    signal.throwIfAborted()
    loading?.abort()
    const current = new AbortController()
    loading = current
    try {
      if (!runtime.access.taxonomy) {
        const [categories, labels] = await Promise.all([
          runtime.editorOptions.articleTypes(current.signal),
          runtime.editorOptions.tags(current.signal),
        ])
        current.signal.throwIfAborted()
        options.value = { articleTypes: categories, tags: labels }
        return
      }
      const [categories, labels] = await Promise.all([
        api.listArticleTypes(undefined, current.signal),
        api.listTags(undefined, current.signal),
      ])
      current.signal.throwIfAborted()
      articleTypes.value = ordered(articleTypes.value, categories)
      tags.value = ordered(tags.value, labels)
      options.value = undefined
    } finally {
      current.abort()
      if (loading === current) loading = undefined
    }
  }

  async function refresh(kind: DictionaryKind) {
    if (kind === "articleType") articleTypes.value = ordered(articleTypes.value, await api.listArticleTypes(undefined, signal))
    else tags.value = ordered(tags.value, await api.listTags(undefined, signal))
  }

  async function refreshOptions(kind: DictionaryKind) {
    const key = kind === "articleType" ? "articleTypes" : "tags"
    const rows = await runtime.editorOptions[key](signal)
    signal.throwIfAborted()
    const previous = options.value ?? { articleTypes: articleTypes.value, tags: tags.value }
    options.value = { ...previous, [key]: rows }
    return rows
  }

  function merge(item: Entry) {
    if (isCategory(item)) articleTypes.value = upsert(articleTypes.value, item)
    else tags.value = upsert(tags.value, item)
  }

  function remove(kind: DictionaryKind, id: number) {
    if (kind === "articleType") articleTypes.value = articleTypes.value.filter(row => row.id !== id)
    else tags.value = tags.value.filter(row => row.id !== id)
  }

  async function resolve(kind: DictionaryKind, target: AuthorTag, requireNewVersion: boolean) {
    const rows = kind === "articleType" ? articleTypes.value : tags.value
    const listed = rows.find(row => row.id === target.id)
    if (listed && listed.version > target.version) return listed
    try {
      const latest = await api[kind](target.id)
      if (latest.version < target.version || (requireNewVersion && latest.version === target.version)) {
        throw new Error("尚未读取到最新版本")
      }
      merge(latest)
      return latest
    } catch (error) {
      if (!(error instanceof HttpRequestError && error.status === 404)) throw error
      remove(kind, target.id)
      return undefined
    }
  }
  return { articleTypes, tags, options, load, refresh, refreshOptions, merge, remove, resolve }
}
