import { expect, test, type Page } from "@playwright/test"
import { Permission } from "../../../src/generated/permissions"
import type { AuthSession } from "../../../src/request/generated"
import { blogOrigin } from "../https"
import { expectSessionRequest, iamLogout, installLogout, logoutPath, mePath, reader, rejectSession, setSessionCookies, unauthorized } from "../session"
import { installMutationRecorder, installReadFixtures } from "./fixtures/api-fixtures"
import { expectExpectedHealth, expectHealthy, gotoReady, observePageHealth, waitForHeroBackground } from "./helpers/page-health"

const sessionKey = "scyg.auth.session"
const loginPath = "/api/v1/auth/login"
const unavailable = /^Failed to load resource: the server responded with a status of 503 \(Service Unavailable\)$/
const article = "/articles/101"
const articleTitle = "在 Edge 中验证中文博客的完整阅读体验"

async function storedSession(page: Page): Promise<string | null> {
  return page.evaluate((key) => localStorage.getItem(key), sessionKey)
}

/** 只模拟服务端完成 IAM 往返后的落地结果，不让前端接触授权码或令牌。 */
async function installLogin(page: Page, returnTo: string, error?: string, afterLogin: AuthSession = reader): Promise<void> {
  await installReadFixtures(page, { session: null, afterLogin })
  await page.route(url => url.pathname === loginPath, async route => {
    const request = route.request()
    expect(request.isNavigationRequest()).toBe(true)
    expect(request.method()).toBe("GET")
    expect(request.postData()).toBeNull()
    expect(await request.headerValue("authorization")).toBeNull()
    expect(request.url()).toBe(`${blogOrigin}${loginPath}?${new URLSearchParams({ returnTo })}`)
    if (!error) await setSessionCookies(page)
    await route.fulfill({ status: 303, headers: { Location: error ? `/login?error=${error}` : returnTo } })
  })
}

for (const [error, message] of [
  ["denied", "该账号未获准访问博客。"],
  ["invalid", "登录请求无效或已过期，请重新登录。"],
  ["exchange", "本次登录未完成，请重新发起登录。"],
  ["unavailable", "登录服务暂不可用。"],
] as const) {
  test(`IAM 回调 ${error} 显示明确提示，不收集密码或保留凭据`, async ({ page }) => {
    const health = observePageHealth(page)
    const mutations = await installMutationRecorder(page)
    await installLogin(page, "/", error)
    await gotoReady(page, "/", page.locator("#hero-profile-name"))
    await page.getByRole("link", { name: "登录", exact: true }).click()

    await expect(page).toHaveURL(`/login?error=${error}`)
    await expect(page.getByRole("alert")).toHaveText(message)
    await expect(page.getByRole("link", { name: "前往 IAM 登录" })).toHaveAttribute("href", `${loginPath}?returnTo=%2F`)
    await expect(page.locator('input[type="password"], input[name="username"]')).toHaveCount(0)
    expect(await storedSession(page)).toBeNull()
    expect(mutations.requests).toEqual([])
    expectExpectedHealth(health, { consoleErrors: [unauthorized, unauthorized] })
  })
}

test("并行登录成功后另一页换码失败，保留当前会话且不要求重新登录", async ({ page }) => {
  await installReadFixtures(page, { session: reader })
  await gotoReady(page, "/login?error=exchange", page.getByText("当前已登录。", { exact: true }))
  await expect(page.getByRole("alert")).toHaveText("本次登录未完成，原会话仍有效。")
  await expect(page.getByRole("link", { name: "前往 IAM 登录" })).toHaveCount(0)
})

test("搜索深链登录后原地恢复，刷新使用本站会话，退出继续前往 IAM", async ({ page }) => {
  const health = observePageHealth(page)
  const returnTo = "/?q=Edge#home-results"
  await installLogin(page, returnTo)
  await installLogout(page)
  const title = page.getByRole("heading", { name: "“Edge”的搜索结果", level: 2 })
  await gotoReady(page, returnTo, title)
  await page.getByRole("link", { name: "登录", exact: true }).click()
  const profile = page.getByRole("link", { name: /测试读者.*个人设置/ })
  await expect(profile).toHaveAttribute("href", reader.settingsUrl)
  await expect(page).toHaveURL(returnTo)
  await expect(title).toBeVisible()
  await waitForHeroBackground(page)
  expect(await storedSession(page)).toBeNull()
  expect(await page.evaluate(() => document.cookie)).not.toContain("__Host-blog-session")

  const restoredRequest = page.waitForRequest(mePath)
  await page.reload({ waitUntil: "domcontentloaded" })
  await expectSessionRequest(await restoredRequest)
  await expect(profile).toBeVisible()
  await expect(title).toBeVisible()
  await waitForHeroBackground(page)
  await page.getByRole("button", { name: "退出登录", exact: true }).click()
  await expect(page).toHaveURL(iamLogout)
  await page.getByRole("link", { name: "返回博客" }).click()
  await expect(page).toHaveURL("/")
  await expect(page.locator("#hero-profile-name")).toBeVisible()
  await waitForHeroBackground(page)
  await expect(page.getByRole("link", { name: "登录", exact: true })).toBeVisible()
  await expect(profile).toHaveCount(0)
  expect(await storedSession(page)).toBeNull()
  expectExpectedHealth(health, { consoleErrors: [unauthorized, unauthorized] })
})

test("没有返回地址时统一登录回首页，普通账号没有写作入口", async ({ page }) => {
  const health = observePageHealth(page)
  await installLogin(page, "/")
  await gotoReady(page, "/login", page.getByRole("heading", { name: "统一身份登录", level: 2 }))
  await page.getByRole("link", { name: "前往 IAM 登录" }).click()
  await expect(page).toHaveURL("/")
  await expect(page.locator("#hero-profile-name")).toBeVisible()
  await expect(page.getByRole("link", { name: /个人设置/ })).toHaveAttribute("href", reader.settingsUrl)
  await expect(page.locator('a[href^="/author"], a[href^="/admin"]')).toHaveCount(0)
  await expect(page.getByTestId("save-article")).toHaveCount(0)
  expectExpectedHealth(health, { consoleErrors: [unauthorized] })
})

const editPath = "/author/articles/101/edit"
for (const allowed of [true, false]) {
  test(`从编辑页登录后${allowed ? "有权返回原文" : "无权回首页并保留登录"}`, async ({ page }) => {
    const health = observePageHealth(page)
    const mutations = await installMutationRecorder(page)
    const session = allowed ? { ...reader, permissions: [Permission.ArticleRead, Permission.ArticleEdit] } : reader
    await installLogin(page, editPath, undefined, session)
    const reads: string[] = []
    page.on("request", request => {
      const path = new URL(request.url()).pathname
      if (path.startsWith("/api/v1/manage/")) reads.push(path)
    })
    const login = page.getByRole("link", { name: "前往 IAM 登录" })
    await gotoReady(page, editPath, login)
    expect(reads).toEqual([])
    await login.click()
    if (allowed) {
      await expect(page.getByTestId("article-title")).toHaveValue(articleTitle)
      await expect(page).toHaveURL(editPath)
      await expect(page.getByTestId("save-article")).toBeEnabled()
      await expect(page.getByRole("link", { name: "分类与标签" })).toHaveCount(0)
      expect(reads.sort()).toEqual(["/api/v1/manage/articles/101", "/api/v1/manage/options/article-types", "/api/v1/manage/options/tags"])
    } else {
      await expect(page).toHaveURL("/")
      await expect(page.getByRole("link", { name: /个人设置/ })).toHaveAttribute("href", reader.settingsUrl)
      await expect(page.getByRole("link", { name: "登录", exact: true })).toHaveCount(0)
      expect(reads).toEqual([])
    }
    expect(mutations.requests).toEqual([])
    expectExpectedHealth(health, { consoleErrors: [unauthorized] })
  })
}

for (const [state, expiresAt] of [["已过期", "2000-01-01T00:00:00Z"], ["未过期", "2099-01-01T00:00:00Z"]] as const) {
  test(`${state}的旧 Bearer 被清除且不读取作者数据`, async ({ page }) => {
    const health = observePageHealth(page)
    const requests: string[] = []
    await installReadFixtures(page, { session: null })
    page.on("request", (request) => {
      if (new URL(request.url()).pathname.startsWith("/api/v1/manage/") && request.method() === "GET") requests.push(request.url())
    })
    await page.addInitScript(({ key, expiresAt }) => localStorage.setItem(key, JSON.stringify({
      accessToken: "obsolete", tokenType: "Bearer", expiresAt,
    })), { key: sessionKey, expiresAt })
    const login = page.getByRole("link", { name: "前往 IAM 登录" })
    await gotoReady(page, editPath, login)
    await expect(login).toHaveAttribute("href", `${loginPath}?returnTo=%2Fauthor%2Farticles%2F101%2Fedit`)
    await expect(page).toHaveURL(editPath)
    expect(await storedSession(page)).toBeNull()
    expect(requests).toEqual([])
    expectExpectedHealth(health, { consoleErrors: [unauthorized] })
  })
}

test("另一标签页发现会话过期后本页重新确认身份，不中断公开阅读", async ({ page, context }) => {
  const health = observePageHealth(page)
  await installReadFixtures(page)
  const title = page.getByRole("heading", { name: articleTitle, level: 1 })
  await gotoReady(page, article, title)
  await expect(page.getByRole("button", { name: "退出登录" })).toBeVisible()
  await context.clearCookies()
  const other = await context.newPage()
  await installReadFixtures(other, { session: null })
  const refresh = page.waitForResponse(mePath)
  await other.goto("/")
  expect((await refresh).status()).toBe(401)
  await expect(page.getByRole("link", { name: "登录", exact: true })).toHaveAttribute("href", `${loginPath}?returnTo=%2Farticles%2F101`)
  await expect(page.getByRole("button", { name: "退出登录" })).toHaveCount(0)
  await expect(title).toBeVisible()
  await expect(page).toHaveURL(article)
  expect(await storedSession(page)).toBeNull()
  expectExpectedHealth(health, { consoleErrors: [unauthorized] })
})

test("恢复中不阻塞公开阅读，503 后由用户重试，403 提供切换账号入口", async ({ page }) => {
  const health = observePageHealth(page)
  await installReadFixtures(page)
  const pending = Promise.withResolvers<void>()
  let reads = 0
  await page.route(mePath, async route => {
    const status = ++reads === 1 ? 503 : 403
    await expectSessionRequest(route.request())
    await pending.promise
    await rejectSession(route, status)
  })
  const title = page.getByRole("heading", { name: articleTitle, level: 1 })
  try {
    await gotoReady(page, article, title)
    await expect(page.getByText("确认登录中…")).toBeVisible()
    expectHealthy(health)
  } finally { pending.resolve() }
  await page.getByRole("button", { name: "会话暂不可用，重试" }).click()
  await expect(page.getByRole("link", { name: "无访问权限，切换账号" })).toHaveAttribute("href", `${loginPath}?returnTo=%2Farticles%2F101`)
  await expect(title).toBeVisible()
  expect(reads).toBe(2)
  expectExpectedHealth(health, {
    consoleErrors: [unavailable, /^Failed to load resource: the server responded with a status of 403 \(Forbidden\)$/],
  })
})

test("退出 503 仍交付地址时继续 IAM，不重放退出", async ({ page }) => {
  const health = observePageHealth(page)
  await installReadFixtures(page)
  await installLogout(page, 503)
  let posts = 0
  page.on("request", request => { if (new URL(request.url()).pathname === logoutPath) posts++ })
  await gotoReady(page, "/", page.locator("#hero-profile-name"))
  await page.getByRole("button", { name: "退出登录" }).click()
  await expect(page).toHaveURL(iamLogout)
  expect(posts).toBe(1)
  expectExpectedHealth(health, { consoleErrors: [unavailable] })
})

test("退出 503 Problem 只回查一次，不能声称已完成统一退出", async ({ page }) => {
  const health = observePageHealth(page)
  await installReadFixtures(page)
  await gotoReady(page, "/", page.locator("#hero-profile-name"))
  const logout = page.getByRole("button", { name: "退出登录" })
  await expect(logout).toBeVisible()
  const requests: string[] = []
  page.on("request", request => {
    const path = new URL(request.url()).pathname
    if (path.startsWith("/api/v1/auth/")) requests.push(`${request.method()} ${path}`)
  })
  await page.route(logoutPath, async route => {
    await expectSessionRequest(route.request())
    await page.context().clearCookies()
    await rejectSession(route, 503)
  })
  await logout.click()
  await expect(page.getByRole("alert")).toContainText("本站已退出，IAM 登录可能仍然有效")
  await expect(page.getByRole("link", { name: "登录", exact: true })).toBeVisible()
  await expect(page).toHaveURL("/")
  expect(requests).toEqual([`POST ${logoutPath}`, `GET ${mePath}`])
  expectExpectedHealth(health, { consoleErrors: [unavailable, unauthorized] })
})
