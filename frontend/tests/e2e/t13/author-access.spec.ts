import { expect, test } from "@playwright/test"
import { Permission } from "../../../src/generated/permissions"
import { zArticlePatch } from "../../../src/request/generated/zod.gen"
import { author, expectSessionRequest, mePath, reader, rejectSession, unauthorized } from "../session"
import { article, installMutationRecorder, installReadFixtures } from "./fixtures/api-fixtures"
import { expectExpectedHealth, expectHealthy, gotoReady, observePageHealth } from "./helpers/page-health"

test("全权限账号从正式写作台进入文章管理、字典和作者 AI", async ({ page }) => {
  const health = observePageHealth(page)
  await installReadFixtures(page, { session: author })
  const mutations = await installMutationRecorder(page)
  const target = article(101)
  // 两个入口都能读到这篇已发布文章，不能只凭标题判断写作台是否走了管理查询。
  const reads: string[] = []
  page.on("request", request => {
    const path = new URL(request.url()).pathname
    if (request.method() === "GET" && /^\/api\/v1\/(?:manage\/)?articles(?:\/\d+)?$/.test(path)) reads.push(path)
  })
  const link = page.getByRole("link", { name: target.title, exact: true })
  await gotoReady(page, "/author", link)
  await expect(page).toHaveURL("/author/articles")
  await expect(page.getByRole("listitem").filter({ has: link })).toContainText(target.author.nickname)
  await link.click()
  await expect(page).toHaveURL("/author/articles/101")
  await expect(page.getByRole("article")).toContainText(target.author.nickname)
  expect(reads).toEqual(["/api/v1/manage/articles", "/api/v1/manage/articles/101"])
  await expect(page.getByRole("link", { name: "编辑文章" })).toHaveAttribute("href", "/author/articles/101/edit")
  await expect(page.getByRole("button", { name: "归档" })).toBeEnabled()
  await expect(page.getByRole("button", { name: "发布", exact: true })).toHaveCount(0)
  await page.getByRole("link", { name: "分类与标签" }).click()
  await expect(page.getByTestId("create-tag")).toBeEnabled()
  await page.getByRole("link", { name: "AI 工作台" }).click()
  await expect(page.getByRole("heading", { name: "AI 工作台", level: 1 })).toBeVisible()
  await expect(page.getByRole("radio")).toHaveCount(4)
  expect(await page.evaluate(() => sessionStorage.getItem("scyg.ai.author.subject"))).toBe(author.user.id)
  expect(mutations.requests).toEqual([])
  expectHealthy(health)
})

test("仅创建权从首页进入新建，可选择未公开字典项但不能维护或直接发布", async ({ page }) => {
  const health = observePageHealth(page)
  await installReadFixtures(page, { session: { ...reader, permissions: [Permission.ArticleCreate] } })
  const mutations = await installMutationRecorder(page)
  const paths: string[] = []
  await page.route(url => url.pathname.startsWith("/api/v1/manage/"), async route => {
    const request = route.request()
    const url = new URL(request.url())
    paths.push(url.pathname)
    if (!url.pathname.startsWith("/api/v1/manage/options/")) return route.fallback()
    await expectSessionRequest(request)
    expect(request.method()).toBe("GET")
    expect(Object.fromEntries(url.searchParams)).toEqual({ page: "1", pageSize: "100" })
    const name = url.pathname.endsWith("/tags") ? "未公开标签" : "未公开分类"
    await route.fulfill({ json: { items: [{ id: 91, name }], page: { number: 1, size: 100, totalItems: 1, totalPages: 1 } } })
  })
  const entry = page.getByRole("link", { name: "写作台", exact: true })
  await gotoReady(page, "/", entry)
  await expect(entry).toHaveAttribute("href", "/author/articles/new")
  await entry.click()
  await expect(page).toHaveURL("/author/articles/new")
  const category = page.getByRole("combobox")
  await category.selectOption({ label: "未公开分类" })
  await expect(category).toHaveValue("91")
  const tag = page.getByRole("checkbox", { name: "未公开标签" })
  await tag.check()
  await expect(tag).toBeChecked()
  await expect(page.getByTestId("save-article")).toBeEnabled()
  await expect(page.getByRole("button", { name: /创建并发布|新增标签|修改标签|删除标签/ })).toHaveCount(0)
  await expect(page.getByRole("link", { name: /文章管理|分类与标签|AI 工作台/ })).toHaveCount(0)
  expect(paths.sort()).toEqual(["/api/v1/manage/options/article-types", "/api/v1/manage/options/tags"])
  expect(mutations.requests).toEqual([])
  expectHealthy(health)
})

test("修订已发布文章不提交发布状态，撤权后复核身份且不重放写入", async ({ page }) => {
  const health = observePageHealth(page)
  const session = { ...reader, permissions: [Permission.ArticleRead, Permission.ArticleEdit] }
  await installReadFixtures(page, { session })
  const mutations = await installMutationRecorder(page)
  await gotoReady(page, "/author/articles/101/edit", page.getByTestId("article-title"))
  const target = article(101)
  const title = "修订后的文章"
  const versions: string[] = []
  let restores = 0
  await page.route(mePath, async route => {
    await expectSessionRequest(route.request())
    restores++
    await route.fulfill({ json: reader })
  })
  await page.route("/api/v1/manage/articles/101", async route => {
    const request = route.request()
    await expectSessionRequest(request)
    expect(request.method()).toBe("PATCH")
    versions.push(request.headers()["if-match"] ?? "")
    const patch = zArticlePatch.parse(request.postDataJSON())
    if (versions.length > 1) return rejectSession(route, 403)
    expect(patch.title).toBe(title)
    await route.fulfill({ headers: { ETag: '"2"' }, json: { ...target, ...patch, version: 2 } })
  })
  await page.getByTestId("article-title").fill(title)
  await page.getByTestId("save-article").click()
  await expect(page.getByText("文章已保存", { exact: true }).first()).toBeVisible()
  await page.getByTestId("article-title").fill("撤权后的未提交内容")
  await page.getByTestId("save-article").click()
  await expect(page).toHaveURL("/")
  await expect(page.getByRole("link", { name: /个人设置/ })).toHaveAttribute("href", reader.settingsUrl)
  await expect(page.getByTestId("article-title")).toHaveCount(0)
  expect(versions).toEqual(['"1"', '"2"'])
  expect(restores).toBe(1)
  expect(mutations.requests).toEqual([])
  expectExpectedHealth(health, { consoleErrors: [/^Failed to load resource: the server responded with a status of 403 \(Forbidden\)$/] })
})

test("换号没有广播时旧页仍按原作者提交，遭拒后清稿且不重放", async ({ page, context }) => {
  const health = observePageHealth(page)
  await installReadFixtures(page, { session: author })
  const title = page.getByTestId("article-title")
  await gotoReady(page, "/author/articles/101/edit", title)
  const original = article(101)
  await expect(title).toHaveValue(original.title)
  await title.fill("旧作者未提交的内容")

  // 模拟回调已更新浏览器会话，但落地页未挂载。两个账号都有编辑权。
  const replacement = { ...reader, allPermissions: true }
  await context.addCookies([{
    name: "__Host-blog-session-e2e", value: "second-session", url: new URL("/", page.url()).href,
    secure: true, httpOnly: true, sameSite: "Lax",
  }])
  await page.route(mePath, async route => {
    expect(await route.request().headerValue("x-expected-user-id")).toBeNull()
    await route.fulfill({ json: replacement })
  })
  const writes: string[] = []
  await page.route(url => url.pathname.startsWith("/api/v1/manage/"), async route => {
    const request = route.request()
    expect(await request.headerValue("cookie")).toContain("__Host-blog-session-e2e=second-session")
    const expected = await request.headerValue("x-expected-user-id")
    if (request.method() === "PATCH") {
      writes.push(expected ?? "")
      return rejectSession(route, 403)
    }
    expect(expected).toBe(replacement.user.id)
    expect(request.method()).toBe("GET")
    if (new URL(request.url()).pathname === "/api/v1/manage/articles/101") return route.fulfill({ json: original })
    const items = new URL(request.url()).pathname.endsWith("/tags")
      ? original.tagIds.map(id => ({ id, name: "标签", version: 1, createdAt: original.createdAt, updatedAt: null }))
      : [{ ...original.articleType, menu: 1, version: 1, createdAt: original.createdAt, updatedAt: null }]
    return route.fulfill({ json: { items, page: { number: 1, size: 20, totalItems: 1, totalPages: 1 } } })
  })
  await page.getByTestId("save-article").click()
  await expect(title).toHaveValue(original.title)
  expect(writes).toEqual([author.user.id])
  expectExpectedHealth(health, { consoleErrors: [/^Failed to load resource: the server responded with a status of 403 \(Forbidden\)$/] })
})

test("复核暂不可用时隐藏草稿，同人恢复保留，换号再进入清空", async ({ page, context }) => {
  const health = observePageHealth(page)
  await installReadFixtures(page, { session: author })
  const mutations = await installMutationRecorder(page)
  const title = page.getByTestId("article-title")
  await gotoReady(page, "/author/articles/new", title)
  await title.fill("仅原账号可见的草稿")
  const replacement = { ...reader, allPermissions: true }
  let checks = 0
  await page.route(mePath, async route => {
    await expectSessionRequest(route.request())
    checks++
    if (checks === 1) return rejectSession(route, 503)
    await route.fulfill({ json: checks === 2 ? author : replacement })
  })
  const other = await context.newPage()
  await installReadFixtures(other, { session: author })
  await other.goto("/")
  const retry = page.getByRole("button", { name: "重新确认登录状态" })
  await expect(retry).toBeVisible()
  await expect(title).toBeHidden()
  await retry.click()
  await expect(title).toBeVisible()
  await expect(title).toHaveValue("仅原账号可见的草稿")
  const switched = await context.newPage()
  await installReadFixtures(switched, { session: replacement })
  await switched.goto("/")
  await expect(title).toHaveValue("")
  await expect(title).toBeVisible()
  expect(await page.evaluate(() => sessionStorage.getItem("scyg.ai.author.subject"))).toBe(replacement.user.id)
  expect(checks).toBe(3)
  expect(mutations.requests).toEqual([])
  expectExpectedHealth(health, { consoleErrors: [/^Failed to load resource: the server responded with a status of 503 \(Service Unavailable\)$/] })
})

test("访客从公开列表到详情均看到原作者的昵称及头像", async ({ page }) => {
  const health = observePageHealth(page)
  await installReadFixtures(page, { session: null })
  const target = article(101)
  const avatarUrl = "https://iam.example.test/avatar.svg"
  target.author.avatarUrl = avatarUrl
  await page.route(avatarUrl, async route => {
    expect(await route.request().headerValue("referer")).toBeNull()
    await route.fulfill({ path: "public/favicon.svg", contentType: "image/svg+xml" })
  })
  await page.route(url => ["/api/v1/articles", "/api/v1/articles/101"].includes(url.pathname), async route => {
    const request = route.request()
    expect(request.method()).toBe("GET")
    expect(await request.headerValue("authorization")).toBeNull()
    const list = { items: [target], page: { number: 1, size: 20, totalItems: 1, totalPages: 1 } }
    await route.fulfill({ json: request.url().endsWith("/101") ? target : list })
  })
  const link = page.locator(".article-list").getByRole("link", { name: target.title, exact: true })
  await gotoReady(page, "/articles", link)
  await expect(page.getByRole("link", { name: "登录", exact: true })).toBeVisible()
  for (const view of ["列表", "详情"]) {
    if (view === "详情") {
      await link.click()
      await expect(page.getByRole("heading", { name: target.title, level: 1 })).toBeVisible()
    }
    const byline = page.getByRole("article").getByText(target.author.nickname, { exact: true })
    await expect(byline).toBeVisible()
    const avatar = page.getByRole("article").locator(`img[src="${avatarUrl}"]`)
    await expect(avatar).toHaveAttribute("referrerpolicy", "no-referrer")
    await avatar.scrollIntoViewIfNeeded()
    await expect.poll(() => avatar.evaluate(image => image instanceof HTMLImageElement && image.naturalWidth > 0)).toBe(true)
  }
  expectExpectedHealth(health, { consoleErrors: [unauthorized] })
})
