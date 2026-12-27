import { createPinia } from "pinia"
import { flushPromises, mount } from "@vue/test-utils"
import { createMemoryHistory, createRouter } from "vue-router"
import { expect, it, vi } from "vitest"
import { createFakeAuthorRuntime } from "../fixtures/fake-author"
import ArticleEditorView from "@/views/author/ArticleEditorView.vue"
import type { ArticleDetail } from "@/types/article"
import { HttpRequestError } from "@/request/http-error"
import ArticleSettings from "@/components/editor/ArticleSettings.vue"

it("路由加载期间一次快速失败的保存也会阻止旧导航带走草稿", async () => {
  const runtime = createFakeAuthorRuntime()
  vi.spyOn(runtime.articles, "create").mockRejectedValue(new HttpRequestError("重复", 409, "CONFLICT", null))
  const started = Promise.withResolvers<void>()
  const chunk = Promise.withResolvers<{ template: string }>()
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: "/author/articles/new", component: ArticleEditorView },
      { path: "/slow", component: () => { started.resolve(); return chunk.promise } },
    ],
  })
  await router.push("/author/articles/new")
  const wrapper = mount(ArticleEditorView, { props: { runtime }, global: { plugins: [router, createPinia()] } })
  try {
    await flushPromises()
    wrapper.getComponent(ArticleSettings).vm.$emit("update:articleTypeId", 1)
    const navigation = router.push("/slow")
    await started.promise
    await wrapper.get('[data-testid="save-article"]').trigger("click")
    await flushPromises()
    expect(wrapper.text()).toContain("文章保存冲突")
    chunk.resolve({ template: "<main/>" })
    await navigation
    expect(router.currentRoute.value.path).toBe("/author/articles/new")
  } finally {
    wrapper.unmount()
  }
})

it("保存中阻止切换和离页，版本冲突后仍可查看草稿并重试", async () => {
  const runtime = createFakeAuthorRuntime()
  const write = Promise.withResolvers<ArticleDetail>()
  const detail = vi.spyOn(runtime.articles, "detail")
  vi.spyOn(runtime.articles, "update").mockReturnValueOnce(write.promise)
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: "/author/articles/new", component: ArticleEditorView },
      { path: "/author/articles/:id/edit", component: ArticleEditorView },
      { path: "/", component: { template: "<main/>" } },
    ],
  })
  await router.push("/author/articles/42/edit")
  const wrapper = mount(ArticleEditorView, { props: { runtime }, global: { plugins: [router, createPinia()] } })
  try {
    await flushPromises()
    const title = () => wrapper.get<HTMLInputElement>('[data-testid="article-title"]')
    await title().setValue("未提交的文章")
    await wrapper.get('[data-testid="save-article"]').trigger("click")
    await router.push("/author/articles/new")
    await router.push("/")
    expect(router.currentRoute.value.path).toBe("/author/articles/42/edit")
    expect(detail).toHaveBeenCalledTimes(1)
    write.reject(new HttpRequestError("版本过期", 412, "STALE", null))
    await flushPromises()
    expect(title().element.value).toBe("未提交的文章")
    expect(wrapper.text()).toContain("文章版本已变化")
    expect(wrapper.get('[data-testid="save-article"]').attributes("disabled")).toBeDefined()
    const server = await runtime.articles.detail(42)
    detail.mockResolvedValueOnce({ ...server, title: "其他作者的新版本", version: 3, status: 2, digest: "其他作者的摘要" })
    await wrapper.get('[aria-label="核对文章"] button').trigger("click")
    await flushPromises()
    expect(wrapper.text()).toContain("其他作者的新版本")
    expect(wrapper.text()).toContain("修改将直接对读者可见")
    expect(wrapper.text()).toContain("其他作者的摘要")
    expect(title().element.value).toBe("未提交的文章")
    await wrapper.get('[aria-label="核对文章"] button:last-child').trigger("click")
    expect(wrapper.get('[aria-label="当前文章状态"]').text()).toContain("已发布")
    expect(wrapper.get('[aria-label="当前文章状态"]').text()).toContain("其他作者的摘要")
    await wrapper.get('[data-testid="save-article"]').trigger("click")
    await flushPromises()
    expect(runtime.articles.update).toHaveBeenLastCalledWith(expect.objectContaining({ id: 42, version: 3 }))
    await router.push("/author/articles/new")
    await flushPromises()
    expect(title().element.value).toBe("")
  } finally {
    wrapper.unmount()
  }
})

it("直接打开已归档文章只显示正文和摘要，不允许更新", async () => {
  const runtime = createFakeAuthorRuntime()
  const article = await runtime.articles.detail(42)
  vi.spyOn(runtime.articles, "detail").mockResolvedValue({ ...article, status: 3 })
  const tags = vi.spyOn(runtime.taxonomy, "listTags").mockRejectedValue(new Error("标签服务离线"))
  const update = vi.spyOn(runtime.articles, "update")
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: "/author/articles/:id/edit", component: ArticleEditorView }],
  })
  await router.push("/author/articles/42/edit")
  const wrapper = mount(ArticleEditorView, { attachTo: document.body, props: { runtime }, global: { plugins: [router, createPinia()] } })
  try {
    await flushPromises()
    expect(wrapper.text()).toContain("已归档")
    expect(tags).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain(article.digest)
    expect(wrapper.find('[data-testid="article-title"]').exists()).toBe(false)
    expect(wrapper.get('textarea[aria-label="只读正文"][readonly]').element).toHaveProperty("value", article.markdown)
    expect(wrapper.find('[data-testid="save-article"]').exists()).toBe(false)
    expect(update).not.toHaveBeenCalled()
  } finally {
    wrapper.unmount()
  }
})

it("新建响应丢失时按提交快照读回，确认后只更新找到的文章", async () => {
  const runtime = createFakeAuthorRuntime()
  const write = Promise.withResolvers<ArticleDetail>()
  const create = vi.spyOn(runtime.articles, "create").mockReturnValueOnce(write.promise)
  const update = vi.spyOn(runtime.articles, "update")
  const server = { ...await runtime.articles.detail(42), title: "First", slug: "first" }
  vi.spyOn(runtime.articles, "detail").mockResolvedValue(server)
  const list = vi.spyOn(runtime.articles, "list").mockResolvedValue({
    items: [server], pageIndex: 0, pageSize: 100, totalItems: 1, totalPages: 1,
  })
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: "/author/articles/new", component: ArticleEditorView },
      { path: "/author/articles/:id/edit", component: ArticleEditorView },
    ],
  })
  await router.push("/author/articles/new")
  const wrapper = mount(ArticleEditorView, { props: { runtime }, global: { plugins: [router, createPinia()] } })
  try {
    await flushPromises()
    const title = wrapper.get<HTMLInputElement>('[data-testid="article-title"]')
    const save = wrapper.get('[data-testid="save-article"]')
    await save.trigger("click")
    expect(create).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain("请选择文章分类")
    wrapper.getComponent(ArticleSettings).vm.$emit("update:articleTypeId", 1)
    await title.setValue("First")
    await save.trigger("click")
    await title.setValue("Second")
    write.reject(new HttpRequestError("请求超时", undefined, "TIMEOUT", null))
    await flushPromises()
    expect(save.attributes("disabled")).toBeDefined()
    await wrapper.get('[aria-label="核对文章"] button').trigger("click")
    await flushPromises()
    expect(list).toHaveBeenCalledWith(expect.objectContaining({ q: "First" }))
    await wrapper.get('[aria-label="核对文章"] button:last-child').trigger("click")
    await flushPromises()
    expect(router.currentRoute.value.path).toBe("/author/articles/42/edit")
    expect(title.element.value).toBe("Second")
    await save.trigger("click")
    await flushPromises()
    expect(create).toHaveBeenCalledTimes(1)
    expect(update).toHaveBeenCalledWith(expect.objectContaining({ id: 42, version: server.version }))
  } finally {
    wrapper.unmount()
  }
})

it("切换文章或返回新建时隔离草稿，忽略旧文章的迟到响应", async () => {
  const base = createFakeAuthorRuntime()
  const article = await base.articles.detail(42)
  const slow = Promise.withResolvers<ArticleDetail>()
  const detail = vi.fn(base.articles.detail).mockReturnValueOnce(slow.promise)
  const update = vi.fn(base.articles.update)
  const runtime = { ...base, articles: { ...base.articles, detail, update } }
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: "/author/articles/new", component: ArticleEditorView },
      { path: "/author/articles/:id/edit", component: ArticleEditorView },
    ],
  })
  await router.push("/author/articles/1/edit")
  const wrapper = mount(ArticleEditorView, { props: { runtime }, global: { plugins: [router, createPinia()] } })
  try {
    await router.push("/author/articles/42/edit")
    await flushPromises()
    const title = () => wrapper.get<HTMLInputElement>('[data-testid="article-title"]')
    expect(title().element.value).toBe(article.title)
    await title().setValue("独立草稿")
    slow.resolve({ ...article, id: 1, version: 5 })
    await flushPromises()
    expect(title().element.value).toBe("独立草稿")
    await wrapper.get('[data-testid="save-article"]').trigger("click")
    await flushPromises()
    expect(update).toHaveBeenCalledWith(expect.objectContaining({ id: 42, version: article.version }))
    await router.push("/author/articles/new")
    await flushPromises()
    expect(title().element.value).toBe("")
    await router.push("/author/articles/invalid/edit")
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toContain("文章标识无效")
    expect(wrapper.get('[data-testid="save-article"]').attributes("disabled")).toBeDefined()
  } finally {
    wrapper.unmount()
  }
})
