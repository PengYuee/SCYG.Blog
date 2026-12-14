import type { ArticleType, Tag } from "@/types/taxonomy"

import { shallowRef } from "vue"

/** 分类与标签依赖契约。 */
export interface TaxonomyApi {
  /** 获取有序分类字典。 */ listArticleTypes(): Promise<readonly ArticleType[]>
  /** 获取标签字典。 */ listTags(): Promise<readonly Tag[]>
}

/** 分类和标签加载状态。 */
export type TaxonomyState =
  | { readonly kind: "idle" }
  | { readonly kind: "loading" }
  | { readonly kind: "ready"; readonly articleTypes: readonly ArticleType[]; readonly tags: readonly Tag[] }
  | { readonly kind: "empty"; readonly articleTypes: readonly []; readonly tags: readonly [] }
  | { readonly kind: "error"; readonly message: string }

/** 分类状态及加载操作。 */
export interface Taxonomy {
  /** 当前判别联合状态。 */ readonly state: TaxonomyState
  /** 普通加载复用在途请求，内容写入后允许替换旧请求。 */ load(force?: boolean): Promise<void>
  /** 从错误状态重试完整字典请求。 */ retry(): Promise<void>
}

export function createTaxonomy(api: TaxonomyApi): Taxonomy {
  const state = shallowRef<TaxonomyState>({ kind: "idle" })

  let generation = 0
  const load = async (force = false): Promise<void> => {
    if (!force && state.value.kind === "loading") return
    const current = ++generation
    state.value = { kind: "loading" }
    try {
      const [articleTypes, tags] = await Promise.all([api.listArticleTypes(), api.listTags()])
      if (current !== generation) return
      // 两个字典均无数据时使用 empty，任一有数据即是可消费的 ready。
      state.value = articleTypes.length === 0 && tags.length === 0
        ? { kind: "empty", articleTypes: [], tags: [] }
        : { kind: "ready", articleTypes, tags }
    } catch (error) {
      if (current !== generation) return
      state.value = { kind: "error", message: error instanceof Error ? error.message : "Taxonomy request failed" }
    }
  }

  return {
    /** 读取最新状态而不暴露可写引用。 */
    get state() { return state.value },
    load,
    /** 仅失败状态允许重试，避免重复请求。 */
    async retry() { if (state.value.kind === "error") await load() },
  }
}
