import type { ListArticleTypeOptionsData, ListTagOptionsData, TaxonomyOption } from "@/request/generated"
import { zTaxonomyOptionList } from "@/request/generated/zod.gen"
import type { HttpTransport } from "@/request/transport"
import { parseBoundary } from "@/types/api"

type OptionRequest = ListArticleTypeOptionsData | ListTagOptionsData

/** 仅供文章选用，不把未公开字典混入访客列表，也不伪造维护所需的版本。 */
export function createEditorOptionsApi(client: HttpTransport) {
  async function list(url: OptionRequest["url"], signal: AbortSignal) {
    const items = new Map<number, TaxonomyOption>()
    for (let page = 1; ; page++) {
      signal.throwIfAborted()
      const params: OptionRequest["query"] = { page, pageSize: 100 }
      const response = await client.get(url, { authPolicy: "author", params, signal })
      signal.throwIfAborted()
      const result = parseBoundary(zTaxonomyOptionList, response.data, "文章编辑选项")
      for (const item of result.items) items.set(item.id, item)
      if (page >= result.page.totalPages) return [...items.values()]
    }
  }
  return {
    articleTypes: (signal: AbortSignal) => list("/api/v1/manage/options/article-types", signal),
    tags: (signal: AbortSignal) => list("/api/v1/manage/options/tags", signal),
  }
}
