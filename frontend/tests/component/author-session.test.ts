import { flushPromises, mount, type VueWrapper } from "@vue/test-utils"
import { createPinia } from "pinia"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { createMemoryHistory, createRouter } from "vue-router"
import App from "@/App.vue"
import { Permission } from "@/generated/permissions"
import { apiServicesKey, createApiServices } from "@/request/api-services"
import type { AgentRun, AuthSession } from "@/request/generated"
import { HttpRequestError } from "@/request/http-error"
import { authNavigationGuard } from "@/router/guards"
import { authorRoutes } from "@/router/modules/author"
import { clearAuthorAiState } from "@/services/ai-session-state"
import type { UploadedArticleImage } from "@/services/author-contracts"
import { authSessionKey, createAuthSessionController } from "@/services/auth-session"
import { useAuthStore } from "@/stores/auth"
import { useUiStore } from "@/stores/ui"
import { createFakeAuthorRepositories, createFakeSession } from "../fixtures/fake-author"

// 保留真实编辑会话；只替换第三方输入、插图回调及预览边界。
const insert = vi.hoisted(() => vi.fn())
vi.mock("md-editor-v3", () => ({
  MdEditor: {
    props: ["modelValue", "onUploadImg", "noImgZoomIn"],
    setup: () => ({ insert, file: new File(["image"], "pending.png") }),
    template: `<div>
      <textarea aria-label="正文" :data-no-zoom="noImgZoomIn" :value="modelValue" @input="$emit('update:modelValue', $event.target.value)" />
      <button @click="onUploadImg([file], insert)">上传图片</button>
    </div>`,
  },
  MdPreview: {
    props: ["modelValue", "noImgZoomIn"],
    template: `<pre :data-no-zoom="noImgZoomIn">{{ modelValue }}</pre>`,
  },
  MdCatalog: { template: "<nav />" },
}))

beforeEach(() => {
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
})
afterEach(() => {
  clearAuthorAiState()
  insert.mockClear()
  vi.unstubAllGlobals()
})

// 先挂载到公共页，让路由守卫和作者布局使用同一份应用注入。
async function workspace(permissions?: string[]) {
  const pinia = createPinia()
  const session = createFakeSession(undefined, permissions)
  const { articles, taxonomy, editorOptions } = createFakeAuthorRepositories(session)
  const client = { get: vi.fn(), post: vi.fn(), patch: vi.fn(), delete: vi.fn() }
  const services = createApiServices(client, "https://blog.test")
  const me = vi.spyOn(services.auth, "me").mockResolvedValue(session)
  const auth = createAuthSessionController(services.auth, useAuthStore(pinia), vi.fn())
  const list = vi.spyOn(services.article, "manageList").mockImplementation(articles.list)
  const detail = vi.spyOn(services.article, "manageDetail").mockImplementation(articles.detail)
  vi.spyOn(services.editorOptions, "articleTypes").mockImplementation(editorOptions.articleTypes)
  vi.spyOn(services.editorOptions, "tags").mockImplementation(editorOptions.tags)
  vi.spyOn(services.articleType, "list").mockImplementation(taxonomy.listArticleTypes)
  vi.spyOn(services.tag, "list").mockImplementation(taxonomy.listTags)
  if (permissions) await auth.restore()
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [...authorRoutes, { path: "/", name: "home", component: { template: "<p>首页</p>" } }],
  })
  router.beforeEach(authNavigationGuard)
  await router.push("/")
  const wrapper = mount(App, {
    attachTo: document.body,
    global: {
      provide: { [authSessionKey]: auth, [apiServicesKey]: services },
      plugins: [pinia, router],
      stubs: { ThemeSwitcher: true },
    },
  })
  async function visit(path: string) {
    await router.push(path)
    await flushPromises()
  }
  return { wrapper, visit, router, session, auth, me, list, detail, articles, services, client, ui: useUiStore(pinia) }
}

async function click(wrapper: VueWrapper, label: string) {
  const button = wrapper.findAll("button").find(item => item.text() === label)
  if (!button) throw new Error(`缺少按钮：${label}`)
  await button.trigger("click")
  await flushPromises()
}

async function confirm(label: string) {
  const button = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')]
    .find(item => item.textContent?.trim() === label)
  if (!button) throw new Error(`缺少确认按钮：${label}`)
  button.click()
  await flushPromises()
}

describe("写作台入口", () => {
  it.each([
    { permissions: [Permission.ArticleRead], path: "/author/articles", link: "文章管理" },
    { permissions: [Permission.ArticleCreate], path: "/author/articles/new", link: "新建文章" },
    { permissions: [Permission.TaxonomyManage], path: "/author/taxonomy", link: "分类与标签" },
  ])("单项授权只开放 $link", async ({ permissions, path, link }) => {
    const { visit, wrapper, router } = await workspace(permissions)
    await visit("/author")
    expect(router.currentRoute.value.path).toBe(path)
    const links = wrapper.findAll('header nav a[href^="/author"]')
    expect(links.map(a => a.text())).toEqual([link])
    expect(links[0]?.attributes("href")).toBe(path)
  }, 15_000)

  it.each([
    { permissions: [], path: "/author" },
    { permissions: [Permission.ArticleRead], path: "/author/articles/new" },
    { permissions: [Permission.ArticleRead], path: "/author/articles/42/edit" },
    { permissions: [Permission.ArticleEdit], path: "/author/articles/42/edit" },
    { permissions: [Permission.ArticleCreate], path: "/author/taxonomy" },
    { permissions: [Permission.AiUse], path: "/author/ai" },
    { permissions: [Permission.ArticleRead], path: "/author/ai/runs/private" },
  ])("$permissions 无权进入 $path 时不挂载目标页", async ({ permissions, path }) => {
    const { visit, router, auth, list, detail, client, services } = await workspace(permissions)
    await visit(path)
    expect(router.currentRoute.value.name).toBe("home")
    expect(auth.currentState().kind).toBe("authenticated")
    expect(list).not.toHaveBeenCalled()
    expect(detail).not.toHaveBeenCalled()
    expect(services.editorOptions.articleTypes).not.toHaveBeenCalled()
    expect(services.tag.list).not.toHaveBeenCalled()
    expect(client.get).not.toHaveBeenCalled()
  })

  it("先打开编辑深链，身份恢复前不读原文；匿名登录保留原地址，恢复后仍须同时有读写权", async () => {
    const { visit, wrapper, router, detail, me, auth } = await workspace()
    const pending = Promise.withResolvers<AuthSession>()
    me.mockReturnValueOnce(pending.promise)
    const restoring = auth.restore()
    await visit("/author/articles/42/edit")
    expect(wrapper.get("main [role=status]").text()).toContain("确认登录")
    expect(detail).not.toHaveBeenCalled()
    pending.reject(new HttpRequestError("未登录", 401, "SESSION_REQUIRED", undefined))
    await restoring
    await flushPromises()
    expect(wrapper.get("main a").attributes("href")).toBe("/api/v1/auth/login?returnTo=%2Fauthor%2Farticles%2F42%2Fedit")
    me.mockResolvedValueOnce(createFakeSession(undefined, [Permission.ArticleEdit]))
    await auth.restore("passive")
    await flushPromises()
    expect(router.currentRoute.value.name).toBe("home")
    expect(detail).not.toHaveBeenCalled()
  })
})

describe("管理文章", () => {
  it("只读账号从管理列表打开他人草稿，两个页面均显示原作者且没有写入入口", async () => {
    const { visit, wrapper, list, detail, client } = await workspace([Permission.ArticleRead])
    await visit("/author/articles")
    await wrapper.get('input[type="search"]').setValue("  富文本  ")
    await wrapper.get("form").trigger("submit")
    await flushPromises()
    expect(list).toHaveBeenLastCalledWith({ q: "富文本", pageModel: { pageIndex: 0, pageSize: 20 } })
    expect(wrapper.get("li").text()).toContain("原作者")
    expect(wrapper.get("li").text()).toContain("草稿")
    expect(wrapper.find('a[href$="/edit"]').exists()).toBe(false)
    await visit(wrapper.get<HTMLAnchorElement>("li a").element.pathname)
    expect(detail).toHaveBeenCalledExactlyOnceWith(42)
    expect(client.get).not.toHaveBeenCalled()
    expect(wrapper.get("article header").text()).toContain("原作者")
    expect(wrapper.get("article pre").attributes("data-no-zoom")).toBe("true")
    expect(wrapper.find("article header a, article header button").exists()).toBe(false)
  })

  it("有编辑权时只为非归档文章提供编辑入口，全权限也不能改删归档文章", async () => {
    const { visit, wrapper, articles, list, detail, me, auth } = await workspace([Permission.ArticleRead, Permission.ArticleEdit])
    const draft = await articles.detail(42)
    const archived = { ...draft, id: 43, status: 3 as const }
    list.mockResolvedValueOnce({ items: [draft, archived], pageIndex: 0, pageSize: 20, totalItems: 2, totalPages: 1 })
    await visit("/author/articles")
    expect(wrapper.findAll('li a[href$="/edit"]').map(a => a.attributes("href"))).toEqual(["/author/articles/42/edit"])
    await visit("/author/articles/42")
    expect(wrapper.get("article header a").attributes("href")).toBe("/author/articles/42/edit")
    expect(wrapper.find("article header button").exists()).toBe(false)
    me.mockResolvedValueOnce({ ...createFakeSession(), allPermissions: true })
    await auth.restore("passive")
    detail.mockResolvedValueOnce(archived)
    await visit("/author/articles/43")
    expect(wrapper.get("article header").text()).toContain("已归档")
    expect(wrapper.find("article header a, article header button").exists()).toBe(false)
  })

  it.each([
    { permission: Permission.ArticlePublish, label: "发布", status: 1, result: "已发布" },
    { permission: Permission.ArticleArchive, label: "归档", status: 2, result: "已归档" },
    { permission: Permission.ArticleDelete, label: "删除", status: 2, result: "暂无文章" },
  ] as const)("没有编辑权也可独立确认$label，并提交当前文章版本", async ({ permission, label, status, result }) => {
    const { visit, wrapper, services, detail, articles } = await workspace([Permission.ArticleRead, permission])
    const publish = vi.spyOn(services.article, "publish").mockImplementation(articles.publish)
    const archive = vi.spyOn(services.article, "archive").mockImplementation(articles.archive)
    const remove = vi.spyOn(services.article, "deleteManage").mockImplementation(articles.delete)
    detail.mockResolvedValueOnce({ ...await articles.detail(42), status, version: 7 })
    await visit("/author/articles/42")
    expect(wrapper.find("article header a").exists()).toBe(false)
    expect(wrapper.findAll("article header button").map(button => button.text())).toEqual([label])
    await click(wrapper, label)
    const action = { 发布: publish, 归档: archive, 删除: remove }[label]
    expect(action).not.toHaveBeenCalled()
    await confirm(`确认${label}`)
    expect(action).toHaveBeenCalledExactlyOnceWith({ id: 42, version: 7 })
    expect(wrapper.get("main").text()).toContain(result)
    if (label !== "删除") {
      expect(wrapper.get("article header").text()).toContain("原作者")
      expect(wrapper.find("article header button").exists()).toBe(false)
    }
  })

  it("发布遇到版本冲突时撤下旧操作，重新加载不重放发布", async () => {
    const { visit, wrapper, services, articles, detail } = await workspace([Permission.ArticleRead, Permission.ArticlePublish])
    const publish = vi.spyOn(services.article, "publish").mockRejectedValue(new HttpRequestError("冲突", 412, "CONFLICT", null))
    await visit("/author/articles/42")
    await click(wrapper, "发布")
    await confirm("确认发布")
    expect(wrapper.get("main [role=alert]").text()).toContain("版本或状态已变化")
    expect(wrapper.find("main article").exists()).toBe(false)
    detail.mockResolvedValueOnce({ ...await articles.detail(42), status: 2, version: 2 })
    await click(wrapper, "重新加载")
    expect(wrapper.get("article header").text()).toContain("版本 2")
    expect(wrapper.find("article header button").exists()).toBe(false)
    expect(publish).toHaveBeenCalledOnce()
  })
})

const title = '[data-testid="article-title"]'
const body = 'textarea[aria-label="正文"]'
const save = '[data-testid="save-article"]'

async function fillDraft(wrapper: VueWrapper) {
  await wrapper.get(title).setValue("我的草稿")
  await wrapper.get(body).setValue("尚未提交的正文")
  await wrapper.get("select").setValue("1")
}

describe("选用字典与保存权限", () => {
  it.each([
    { permissions: [Permission.ArticleCreate], button: "保存草稿", status: 1 },
    { permissions: [Permission.ArticleCreate, Permission.ArticlePublish], button: "创建并发布", status: 2 },
  ])("没有管理读权也能选未公开字典并$button，成功后不得重复创建或回查", async ({ permissions, button, status }) => {
    const { wrapper, visit, services, articles, list, detail, router } = await workspace(permissions)
    vi.mocked(services.editorOptions.articleTypes).mockResolvedValueOnce([{ id: 1, name: "未公开分类" }])
    vi.mocked(services.editorOptions.tags).mockResolvedValueOnce([{ id: 9, name: "未使用标签" }])
    const create = vi.spyOn(services.article, "create").mockImplementation(articles.create)
    await visit("/author/articles/new")
    expect(wrapper.text().includes("创建并发布")).toBe(status === 2)
    expect(wrapper.get("select").text()).toContain("未公开分类")
    expect(wrapper.get("fieldset").text()).toContain("未使用标签")
    expect(wrapper.find("fieldset button, [role=combobox]").exists()).toBe(false)
    expect(services.articleType.list).not.toHaveBeenCalled()
    expect(services.tag.list).not.toHaveBeenCalled()
    await fillDraft(wrapper)
    await wrapper.get('input[type="checkbox"]').setValue(true)
    await click(wrapper, button)
    expect(create).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ status, articleTypeId: 1, tagIds: [9] }))
    expect(router.currentRoute.value.path).toBe("/author/articles/new")
    expect(wrapper.get('textarea[readonly]').element).toHaveProperty("value", "尚未提交的正文")
    expect(wrapper.find(`${save}, main a`).exists()).toBe(false)
    expect(wrapper.text()).not.toContain("创建并发布")
    await click(wrapper, "继续新建")
    expect(wrapper.get(title).element).toHaveProperty("value", "")
    expect(detail).not.toHaveBeenCalled()
    expect(list).not.toHaveBeenCalled()
  })

  it("只读写正文的编辑者可直接修改他人线上文章并保留共享图片，不提交状态或改署名", async () => {
    const { wrapper, visit, services, detail, articles } = await workspace([Permission.ArticleRead, Permission.ArticleEdit])
    const image = `![示例](/media/article-images/${"d".repeat(32)}.png)`
    const article = { ...await articles.detail(42), status: 2 as const, markdown: image }
    detail.mockResolvedValueOnce(article)
    const markdown = `新正文\n${image}`
    const update = vi.spyOn(services.article, "update").mockResolvedValue({ ...article, markdown, version: 2 })
    await visit("/author/articles/42/edit")
    expect(wrapper.text()).toContain("再次保存后，修改将直接对读者可见")
    expect(wrapper.get("select").element).toHaveProperty("value", "1")
    expect(wrapper.get('input[type="checkbox"]').element).toHaveProperty("checked", true)
    const editor = wrapper.get<HTMLTextAreaElement>(body)
    expect(editor.element.value).toBe(image)
    await editor.setValue(`新正文\n${editor.element.value}`)
    await click(wrapper, "保存文章")
    expect(update).toHaveBeenCalledExactlyOnceWith({ id: 42, version: 1, changes: expect.objectContaining({ markdown }) })
    const changes = update.mock.calls[0]?.[0].changes
    expect(changes).not.toHaveProperty("status")
    expect(changes).not.toHaveProperty("author")
    expect(wrapper.text()).toContain("文章已保存")
  })

  it("归档文章即使通过编辑深链打开也只能复制，不加载写入选项", async () => {
    const { wrapper, visit, services, detail, articles } = await workspace([Permission.ArticleRead, Permission.ArticleEdit])
    detail.mockResolvedValueOnce({ ...await articles.detail(42), status: 3 })
    await visit("/author/articles/42/edit")
    expect(wrapper.text()).toContain("已归档，不能再修改")
    expect(wrapper.get("textarea").attributes("readonly")).toBeDefined()
    expect(wrapper.find(save).exists()).toBe(false)
    expect(services.editorOptions.articleTypes).not.toHaveBeenCalled()
    expect(services.editorOptions.tags).not.toHaveBeenCalled()
  })
})

describe("被动复核时的工作区", () => {
  it("身份未确认时立即撤下传送到 body 的发布确认和全局通知，换号后不恢复", async () => {
    const { wrapper, visit, ui, me, auth, session, client } = await workspace([Permission.ArticleRead, Permission.ArticlePublish])
    await visit("/author/articles/42")
    const draftTitle = wrapper.get("article h1").text()
    ui.showToast("info", "旧账号的未公开标签")
    await click(wrapper, "发布")
    expect(document.body.querySelector('[role="dialog"]')?.textContent).toContain(draftTitle)
    expect(wrapper.find('[role="dialog"]').exists()).toBe(false)
    expect(wrapper.text()).toContain("旧账号的未公开标签")
    const pending = Promise.withResolvers<AuthSession>()
    me.mockReturnValueOnce(pending.promise)
    const checking = auth.restore("passive")
    await flushPromises()
    expect(wrapper.get("article h1").isVisible()).toBe(false)
    expect(document.body.querySelector('[role="dialog"]')).toBeNull()
    expect(document.body.textContent).not.toContain("旧账号的未公开标签")
    pending.resolve(createFakeSession("b".repeat(32), session.permissions))
    await checking
    await flushPromises()
    expect(wrapper.get("article h1").isVisible()).toBe(true)
    expect(document.body.querySelector('[role="dialog"]')).toBeNull()
    expect(document.body.textContent).not.toContain("旧账号的未公开标签")
    expect(client.post).not.toHaveBeenCalled()
  })

  it.each(["复核期间", "同人恢复后"])("上传在%s返回，不调用旧插图回调，明确提示并在保存离页后仍取消临时图片", async timing => {
    const { wrapper, visit, me, auth, session, services, articles } = await workspace([Permission.ArticleCreate])
    const upload = Promise.withResolvers<UploadedArticleImage>()
    const id = "c".repeat(32)
    const image = { id, url: `/media/article-images/${id}.png`, expiresAt: "2099-01-01T00:00:00Z" }
    const start = vi.spyOn(services.articleImage, "uploadImage").mockReturnValue(upload.promise)
    const cancel = vi.spyOn(services.articleImage, "deleteImage").mockResolvedValue(true)
    const create = vi.spyOn(services.article, "create").mockImplementation(articles.create)
    await visit("/author/articles/new")
    await fillDraft(wrapper)
    expect(wrapper.get(body).attributes("data-no-zoom")).toBe("true")
    expect(wrapper.get("pre").attributes("data-no-zoom")).toBe("true")
    await click(wrapper, "上传图片")
    expect(start).toHaveBeenCalledOnce()
    const pending = Promise.withResolvers<AuthSession>()
    me.mockReturnValueOnce(pending.promise)
    const checking = auth.restore("passive")
    await flushPromises()
    expect(wrapper.find(body).exists()).toBe(false)
    if (timing === "复核期间") {
      upload.resolve(image)
      await flushPromises()
      expect(wrapper.text()).not.toContain("图片上传失败")
    }
    pending.resolve(session)
    await checking
    await flushPromises()
    if (timing === "同人恢复后") {
      upload.resolve(image)
      await flushPromises()
    }
    expect(insert).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain("图片上传失败")
    expect(wrapper.get(body).element).toHaveProperty("value", "尚未提交的正文")
    await click(wrapper, "保存草稿")
    expect(create).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ markdown: "尚未提交的正文" }))
    expect(wrapper.text()).toContain("文章已保存")
    await visit("/")
    expect(cancel).toHaveBeenCalledExactlyOnceWith(image.id)
  })

  it("me 返回 503 只冻结工作区，同人重试保留未提交正文和已读回的冲突版本", async () => {
    const { wrapper, visit, services, articles, detail, me, auth } = await workspace([Permission.ArticleRead, Permission.ArticleEdit])
    const update = vi.spyOn(services.article, "update").mockRejectedValue(new HttpRequestError("版本变化", 412, "CONFLICT", null))
    await visit("/author/articles/42/edit")
    await wrapper.get(body).setValue("我的本地修改")
    await click(wrapper, "保存文章")
    detail.mockResolvedValueOnce({ ...await articles.detail(42), version: 3, markdown: "他人刚保存的内容" })
    await click(wrapper, "读取服务端文章")
    const remote = '[aria-label="核对文章"] pre'
    expect(wrapper.get(remote).text()).toBe("他人刚保存的内容")
    me.mockRejectedValueOnce(new HttpRequestError("暂时不可用", 503, "UNAVAILABLE", undefined))
    await auth.restore("passive")
    await flushPromises()
    expect(wrapper.text()).toContain("会话服务暂不可用")
    expect(wrapper.get(remote).isVisible()).toBe(false)
    expect(wrapper.get(save).element.closest("[inert]")).not.toBeNull()
    await click(wrapper, "重新确认登录状态")
    expect(wrapper.get(body).element).toHaveProperty("value", "我的本地修改")
    expect(wrapper.get(remote).isVisible()).toBe(true)
    expect(wrapper.get(remote).text()).toBe("他人刚保存的内容")
    expect(wrapper.get(save).attributes("disabled")).toBeDefined()
    await click(wrapper, "已核对，保留草稿并采用此版本")
    expect(wrapper.get(save).attributes("disabled")).toBeUndefined()
    expect(update).toHaveBeenCalledOnce()
  })

  it("同样有创建权的另一账号只能得到新工作区，不能看到上个账号的草稿", async () => {
    const { wrapper, visit, session, me, auth } = await workspace([Permission.ArticleCreate])
    await visit("/author/articles/new")
    await fillDraft(wrapper)
    me.mockResolvedValueOnce(createFakeSession("b".repeat(32), session.permissions))
    await auth.restore("passive")
    await flushPromises()
    expect(wrapper.get(title).element).toHaveProperty("value", "")
    expect(wrapper.get(body).element).toHaveProperty("value", "")
    expect(wrapper.text()).not.toContain("尚未提交的正文")
  })

  it("无管理读权的创建结果不明时锁住重提，不回查管理文章；撤权后清理草稿", async () => {
    const { wrapper, visit, services, list, detail, me, auth, router } = await workspace([Permission.ArticleCreate])
    const create = vi.spyOn(services.article, "create").mockRejectedValue(new HttpRequestError("服务不可用", 503, "UNAVAILABLE", null))
    await visit("/author/articles/new")
    await fillDraft(wrapper)
    await click(wrapper, "保存草稿")
    expect(wrapper.text()).toContain("创建结果未确认")
    expect(wrapper.get(save).attributes("disabled")).toBeDefined()
    expect(list).not.toHaveBeenCalled()
    expect(detail).not.toHaveBeenCalled()
    me.mockResolvedValueOnce(createFakeSession())
    await auth.restore("passive")
    await flushPromises()
    expect(router.currentRoute.value.name).toBe("home")
    expect(wrapper.text()).not.toContain("尚未提交的正文")
    expect(create).toHaveBeenCalledOnce()
  })
})

it.each(["同人仍有权", "撤销 AI 权限"])("事件刷新被复核打断，任务页仅在同人仍有权时自动续订：%s", async outcome => {
  const { wrapper, visit, auth, me, session, services, client, router } = await workspace([Permission.ArticleRead, Permission.AiUse])
  const run: AgentRun = {
    runId: "writing", capability: "write", status: "running", recipeId: "writing-v1", recipeVersion: "v1",
    createdAt: "2026-10-10T00:00:00Z", updatedAt: "2026-10-10T00:00:00Z",
    streamUrl: "/api/v1/runs/writing/events", result: null, failure: null, pendingInteraction: null,
  }
  const get = vi.spyOn(services.ai, "get").mockImplementation(async () => {
    auth.captureAuthor()
    return run
  })
  const events = vi.spyOn(services.ai, "events").mockImplementation(async (_run, _identity, signal, _cursor, _emit, ready) => {
    ready?.()
    await new Promise<void>(resolve => signal.addEventListener("abort", () => resolve(), { once: true }))
  })
  await visit("/author/ai/runs/writing")
  expect(wrapper.get('nav a[href="/author/ai"]').text()).toBe("AI 工作台")
  expect(wrapper.text()).toContain("已连接")
  const first = events.mock.calls[0]
  if (!first) throw new Error("作者任务没有订阅事件")
  const pending = Promise.withResolvers<AuthSession>()
  me.mockReturnValueOnce(pending.promise)
  const checking = auth.restore("passive")
  await flushPromises()
  first[4]({ event: "message", data: JSON.stringify({ event_id: "evt", run_id: "writing", kind: "生成大纲" }), cursor: "after-evt" })
  await flushPromises()
  expect(first[2].aborted).toBe(true)
  expect(events).toHaveBeenCalledOnce()
  expect(get).toHaveBeenCalledTimes(2)
  pending.resolve(outcome === "同人仍有权" ? session : createFakeSession(session.user.id, [Permission.ArticleRead]))
  await checking
  await flushPromises()
  expect(client.post).not.toHaveBeenCalled()
  if (outcome === "撤销 AI 权限") {
    expect(router.currentRoute.value.name).toBe("home")
    expect(wrapper.text()).not.toContain("生成大纲")
    expect(get).toHaveBeenCalledTimes(2)
    expect(events).toHaveBeenCalledOnce()
    return
  }
  expect(get).toHaveBeenCalledTimes(3)
  expect(events).toHaveBeenCalledTimes(2)
  expect(events.mock.calls[1]?.[1]).toBe("author")
  expect(events.mock.calls[1]?.[3]).toBe("after-evt")
  expect(wrapper.text()).toContain("已连接")
  expect(wrapper.text()).toContain("生成大纲")

  get.mockRejectedValueOnce(new HttpRequestError("任务不可访问", 404, "NOT_FOUND", undefined))
  await click(wrapper, "查询最新状态")
  expect(wrapper.get('[role="alert"]').text()).toContain("任务不可访问")
  expect(wrapper.text()).not.toContain("生成大纲")
  expect(wrapper.find("main button").exists()).toBe(false)
  expect(events.mock.calls[1]?.[2].aborted).toBe(true)
  expect(get.mock.calls.every(([, identity]) => identity === "author")).toBe(true)
})
