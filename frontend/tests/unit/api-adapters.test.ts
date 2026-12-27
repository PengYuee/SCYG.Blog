import { describe, expect, it, vi } from "vitest"
import { createAuthApi, iamUrl, loginUrl } from "@/request/api/auth"
import { createArticleApi } from "@/request/api/article"
import { createArticleTypeApi } from "@/request/api/article-type"
import { createEditorOptionsApi } from "@/request/api/editor-options"
import type { Article } from "@/request/generated"
import { createPublicTaxonomyApi } from "@/request/api/public-taxonomy"
import { createTagApi } from "@/request/api/tag"
import type { HttpTransport } from "@/request/transport"
import { blogSession } from "./auth-fixture"

const articleType = { id: 2, name: "Tech", image: "/images/tech.png" }
const author = { nickname: "原作者", avatarUrl: "https://iam.test/original.png" }
const article: Article = { id: 7, author, title: "T", slug: "typed", digest: "D", content: "M", articleTypeId: 2, articleType, tagIds: [3], status: 2, support: 0, comment: 0, visited: 0, version: 1, createdAt: "2026-07-11T00:00:00Z", updatedAt: null }
const page = { number: 1, size: 20, totalItems: 1, totalPages: 1 }

it("管理接口创建与列表读取均接受 60 个 Unicode 码点的名称", async () => {
  const transport = client()
  const name = "𠮷".repeat(60)
  const tag = { ...managedTag, name }
  const category = { ...managedType, name }
  vi.mocked(transport.post).mockResolvedValueOnce({ data: tag }).mockResolvedValueOnce({ data: category })
  vi.mocked(transport.get)
    .mockResolvedValueOnce({ data: { items: [tag], page } })
    .mockResolvedValueOnce({ data: { items: [category], page } })
    .mockResolvedValueOnce({ data: { items: [{ ...tag, name: name + "字" }], page } })
  const tags = createTagApi(transport)
  const categories = createArticleTypeApi(transport, "https://api.test")
  expect((await tags.create(name)).name).toBe(name)
  expect((await categories.create({ name, menu: 1, image: null })).name).toBe(name)
  expect((await tags.list())[0]?.name).toBe(name)
  expect((await categories.list())[0]?.name).toBe(name)
  await expect(tags.list()).rejects.toThrow()
})
const managedType = { id: 4, name: "Tech", image: "/images/tech.png", menu: 3, version: 7, createdAt: "2026-07-11T00:00:00Z", updatedAt: null }
const managedTag = { id: 5, name: "Vue", version: 3, createdAt: "2026-07-11T00:00:00Z", updatedAt: null }

const publicType = { id: 2, name: "Tech", image: "/images/tech.png", articleCount: 4 }
const publicTag = { id: 5, name: "Vue", articleCount: 3 }


function client(): HttpTransport { return { get: vi.fn(), post: vi.fn(), patch: vi.fn(), delete: vi.fn() } }

describe("文章编辑选项", () => {
  it.each([
    ["articleTypes", "/api/v1/manage/options/article-types"],
    ["tags", "/api/v1/manage/options/tags"],
  ] as const)("%s 使用作者身份分页读取并合并跨页重复项", async (kind, path) => {
    const transport = client()
    const signal = new AbortController().signal
    const items = Array.from({ length: 100 }, (_, index) => ({ id: index + 1, name: `选项${index + 1}` }))
    const next = [{ id: 100, name: "新名称" }, { id: 101, name: "未公开使用" }]
    const firstPage = { number: 1, size: 100, totalItems: 102, totalPages: 2 }
    vi.mocked(transport.get)
      .mockResolvedValueOnce({ data: { items, page: firstPage } })
      .mockResolvedValueOnce({ data: { items: next, page: { ...firstPage, number: 2 } } })
    const options = await createEditorOptionsApi(transport)[kind](signal)
    expect(transport.get).toHaveBeenCalledTimes(2)
    for (const number of [1, 2]) {
      expect(transport.get).toHaveBeenNthCalledWith(number, path, { authPolicy: "author", params: { page: number, pageSize: 100 }, signal })
    }
    expect(options).toEqual([...items.slice(0, 99), ...next])
  })

  it("编辑器不把维护资源当作普通选项", async () => {
    const transport = client()
    vi.mocked(transport.get).mockResolvedValue({ data: { items: [managedTag], page } })
    await expect(createEditorOptionsApi(transport).tags(new AbortController().signal)).rejects.toMatchObject({ code: "API_PARSE_ERROR" })
  })

  it("阅读中途取消后不再请求后页", async () => {
    const transport = client()
    const pending = Promise.withResolvers<{ data: unknown }>()
    vi.mocked(transport.get).mockReturnValueOnce(pending.promise)
    const controller = new AbortController()
    const loading = createEditorOptionsApi(transport).tags(controller.signal)
    controller.abort()
    pending.resolve({ data: { items: [{ id: 1, name: "Vue" }], page: { number: 1, size: 100, totalItems: 101, totalPages: 2 } } })
    await expect(loading).rejects.toMatchObject({ name: "AbortError" })
    expect(transport.get).toHaveBeenCalledOnce()
  })
})

it.each(["tag", "articleType"])("离开页面后 %s 不再请求第二页", async kind => {
  const transport = client()
  const first = Promise.withResolvers<{ data: unknown }>()
  vi.mocked(transport.get).mockReturnValueOnce(first.promise)
  const api = kind === "tag" ? createTagApi(transport) : createArticleTypeApi(transport, "https://api.test")
  const controller = new AbortController()
  const loading = api.list(undefined, controller.signal)
  controller.abort()
  first.resolve({ data: {
    items: [kind === "tag" ? managedTag : managedType],
    page: { number: 1, size: 100, totalItems: 101, totalPages: 2 },
  } })
  await expect(loading).rejects.toMatchObject({ name: "AbortError" })
  expect(transport.get).toHaveBeenCalledTimes(1)
})

describe("current v1 API contract mappings", () => {
  it("统一登录导航到本站入口，完整保留返回页的查询参数和锚点", () => {
    const target = "/?q=Vue%20Router&mode=ai#home-results"
    const url = new URL(loginUrl(target), "https://blog.test")
    expect(url.origin + url.pathname).toBe("https://blog.test/api/v1/auth/login")
    expect([...url.searchParams]).toEqual([["returnTo", target]])
    expect(url.hash).toBe("")
  })

  it.each(["//evil.example/path", "http://iam.test/logout", "javascript:alert(1)", "https://user@iam.test/"])("拒绝不安全的 IAM 导航地址 %s", (url) => {
    expect(iamUrl(url)).toBeUndefined()
  })

  it("通过本站会话读取当前用户和权限，不缓存身份响应", async () => {
    const transport = client()
    const session = blogSession()
    vi.mocked(transport.get).mockResolvedValue({ data: session })

    await expect(createAuthApi(transport).me()).resolves.toEqual(session)
    expect(transport.get).toHaveBeenCalledWith("/api/v1/auth/me", { authPolicy: "session", fetchOptions: { cache: "no-store" } })
    expect(transport.post).not.toHaveBeenCalled()
  })

  it("拒绝携带旧令牌的会话响应", async () => {
    const transport = client()
    vi.mocked(transport.get).mockResolvedValue({ data: { ...blogSession(), accessToken: "legacy" } })
    await expect(createAuthApi(transport).me()).rejects.toMatchObject({ code: "API_PARSE_ERROR" })
  })
  it("reads public taxonomy from non-management routes and maps counts", async () => {
    const transport = client()
    vi.mocked(transport.get)
      .mockResolvedValueOnce({ data: { items: [publicType], page: { number: 1, size: 100, totalItems: 1, totalPages: 1 } } })
      .mockResolvedValueOnce({ data: { items: [publicTag], page: { number: 1, size: 100, totalItems: 1, totalPages: 1 } } })
    const api = createPublicTaxonomyApi(transport, "https://api.test")
    await expect(api.listArticleTypes(" tech ")).resolves.toEqual([{ id: 2, name: "Tech", imageUrl: "https://api.test/images/tech.png", menu: 0, articleCount: 4 }])
    await expect(api.listTags(" vue ")).resolves.toEqual([{ id: 5, name: "Vue", articleCount: 3 }])
    expect(transport.get).toHaveBeenNthCalledWith(1, "/api/v1/article-types", { authPolicy: "none", params: { pageSize: 100, q: "tech", page: 1 } })
    expect(transport.get).toHaveBeenNthCalledWith(2, "/api/v1/tags", { authPolicy: "none", params: { pageSize: 100, q: "vue", page: 1 } })
  })
  it("maps article list search filters and zero-based pagination to v1", async () => {
    const transport = client()
    vi.mocked(transport.get).mockResolvedValue({ data: { items: [article], page } })
    const result = await createArticleApi(transport).list({ q: "  typed  ", tagId: 3, articleTypeId: 2, pageModel: { pageIndex: 1, pageSize: 20 } })
    expect(transport.get).toHaveBeenCalledWith("/api/v1/articles", { authPolicy: "none", params: { page: 2, pageSize: 20, sort: "-createdAt", articleTypeId: 2, tagId: 3, q: "typed" } })
    expect(result.items[0]).toMatchObject({ id: 7, author, markdown: "M", articleTypeId: 2, articleType: { id: 2, name: "Tech", imageUrl: "/images/tech.png" } })
  })

  it("maps article detail from the current v1 route", async () => {
    const transport = client()
    vi.mocked(transport.get).mockResolvedValue({ data: article })
    const result = await createArticleApi(transport).detail(7)
    expect(transport.get).toHaveBeenCalledWith("/api/v1/articles/7", { authPolicy: "none" })
    expect(result.markdown).toBe("M")
    expect(result.author).toEqual(author)
  })
  it("maps management article list and detail to generated read routes", async () => {
    const transport = client()
    vi.mocked(transport.get)
      .mockResolvedValueOnce({ data: { items: [article], page } })
      .mockResolvedValueOnce({ data: article })
    const api = createArticleApi(transport)
    const list = await api.manageList({ q: "  typed  ", tagId: 3, articleTypeId: 2, pageModel: { pageIndex: 1, pageSize: 20 } })
    const detail = await api.manageDetail(7)
    expect(transport.get).toHaveBeenNthCalledWith(1, "/api/v1/manage/articles", { authPolicy: "author", params: { page: 2, pageSize: 20, sort: "-createdAt", articleTypeId: 2, tagId: 3, q: "typed" } })
    expect(transport.get).toHaveBeenNthCalledWith(2, "/api/v1/manage/articles/7", { authPolicy: "author" })
    expect(list.items[0]?.markdown).toBe("M")
    expect(list.items[0]?.author).toEqual(author)
    expect(detail.id).toBe(7)
    expect(detail.author).toEqual(author)
  })

  it("reads every managed article-type page and preserves image mapping", async () => {
    const transport = client()
    vi.mocked(transport.get)
      .mockResolvedValueOnce({ data: { items: [{ ...managedType, id: 2 }], page: { ...page, size: 100, totalItems: 2, totalPages: 2 } } })
      .mockResolvedValueOnce({ data: { items: [{ ...managedType, id: 3, name: "Life", image: null, menu: 2 }], page: { ...page, number: 2, size: 100, totalItems: 2, totalPages: 2 } } })
    const result = await createArticleTypeApi(transport, "https://api.test").list(" tech ")
    expect(transport.get).toHaveBeenNthCalledWith(1, "/api/v1/manage/article-types", { authPolicy: "author", params: { pageSize: 100, q: "tech", page: 1 } })
    expect(transport.get).toHaveBeenNthCalledWith(2, "/api/v1/manage/article-types", { authPolicy: "author", params: { pageSize: 100, q: "tech", page: 2 } })
    expect(result).toEqual([{ id: 2, name: "Tech", imageUrl: "https://api.test/images/tech.png", menu: 3, version: 7 }, { id: 3, name: "Life", imageUrl: null, menu: 2, version: 7 }])
  })

  it("creates and deletes managed article types with version tags", async () => {
    const transport = client()
    vi.mocked(transport.post).mockResolvedValue({ data: managedType })
    const result = await createArticleTypeApi(transport, "https://api.test").create({ name: "Tech", image: "/images/tech.png", menu: 3 })
    expect(transport.post).toHaveBeenCalledWith("/api/v1/manage/article-types", { name: "Tech", image: "/images/tech.png", menu: 3 }, { authPolicy: "author" })
    expect(result).toMatchObject({ id: 4, menu: 3, version: 7 })
    await createArticleTypeApi(transport, "https://api.test").delete({ id: 4, version: 7 })
    expect(transport.delete).toHaveBeenCalledWith("/api/v1/manage/article-types/4", { authPolicy: "author", headers: { "If-Match": "\"7\"" } })
  })

  it("reads every managed tag page and preserves version", async () => {
    const transport = client()
    vi.mocked(transport.get)
      .mockResolvedValueOnce({ data: { items: [{ ...managedTag, id: 3 }], page: { ...page, size: 100, totalItems: 2, totalPages: 2 } } })
      .mockResolvedValueOnce({ data: { items: [{ ...managedTag, id: 4, name: "TypeScript" }], page: { ...page, number: 2, size: 100, totalItems: 2, totalPages: 2 } } })
    const result = await createTagApi(transport).list(" vue ")
    expect(transport.get).toHaveBeenNthCalledWith(1, "/api/v1/manage/tags", { authPolicy: "author", params: { pageSize: 100, q: "vue", page: 1 } })
    expect(transport.get).toHaveBeenNthCalledWith(2, "/api/v1/manage/tags", { authPolicy: "author", params: { pageSize: 100, q: "vue", page: 2 } })
    expect(result).toEqual([{ id: 3, name: "Vue", version: 3 }, { id: 4, name: "TypeScript", version: 3 }])
  })

  it("creates and deletes managed tags", async () => {
    const transport = client()
    vi.mocked(transport.post).mockResolvedValue({ data: managedTag })
    const result = await createTagApi(transport).create("Vue")
    expect(transport.post).toHaveBeenCalledWith("/api/v1/manage/tags", { name: "Vue" }, { authPolicy: "author" })
    expect(result).toEqual({ id: 5, name: "Vue", version: 3 })
    await createTagApi(transport).delete({ id: 5, version: 3 })
    expect(transport.delete).toHaveBeenCalledWith("/api/v1/manage/tags/5", { authPolicy: "author", headers: { "If-Match": "\"3\"" } })
  })

  it("rejects a created tag resource without a version", async () => {
    const transport = client()
    vi.mocked(transport.post).mockResolvedValue({ data: { id: 5, name: "Vue", createdAt: "2026-07-11T00:00:00Z", updatedAt: null } })
    await expect(createTagApi(transport).create("Vue")).rejects.toThrow()
  })

  it("maps management article creation and patch to camelCase body", async () => {
    const transport = client()
    vi.mocked(transport.post).mockResolvedValue({ data: article })
    vi.mocked(transport.patch).mockResolvedValue({ data: { ...article, version: 2, content: "updated" } })
    const api = createArticleApi(transport)
    const created = await api.create({ title: "T", slug: "typed", digest: "D", markdown: "M", articleTypeId: 2, tagIds: [3], status: 1 })
    const updated = await api.update({ id: 7, version: 1, changes: { title: "T2", slug: "typed", digest: "D2", markdown: "updated", articleTypeId: 2, tagIds: [3] } })
    expect(transport.post).toHaveBeenCalledWith("/api/v1/manage/articles", { title: "T", slug: "typed", digest: "D", content: "M", articleTypeId: 2, tagIds: [3], status: 1 }, { authPolicy: "author" })
    expect(transport.patch).toHaveBeenCalledWith("/api/v1/manage/articles/7", { title: "T2", slug: "typed", digest: "D2", content: "updated", articleTypeId: 2, tagIds: [3] }, { authPolicy: "author", headers: { "If-Match": "\"1\"" } })
    expect(created).toMatchObject({ id: 7, markdown: "M" })
    expect(updated).toMatchObject({ author, markdown: "updated", version: 2 })
    expect(transport.get).not.toHaveBeenCalled()
  })

  it("maps article lifecycle actions to versioned management endpoints", async () => {
    const transport = client()
    vi.mocked(transport.delete).mockResolvedValue({ data: undefined })
    vi.mocked(transport.post).mockResolvedValue({ data: article })
    const api = createArticleApi(transport)
    await api.deleteManage({ id: 7, version: 3 })
    await api.publish({ id: 7, version: 3 })
    await api.archive({ id: 7, version: 4 })
    expect(transport.delete).toHaveBeenCalledWith("/api/v1/manage/articles/7", { authPolicy: "author", headers: { "If-Match": "\"3\"" } })
    expect(transport.post).toHaveBeenNthCalledWith(1, "/api/v1/manage/articles/7/publish", undefined, { authPolicy: "author", headers: { "If-Match": "\"3\"" } })
    expect(transport.post).toHaveBeenNthCalledWith(2, "/api/v1/manage/articles/7/archive", undefined, { authPolicy: "author", headers: { "If-Match": "\"4\"" } })
  })
})
