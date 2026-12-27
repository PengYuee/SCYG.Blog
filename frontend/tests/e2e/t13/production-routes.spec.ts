import { expect, test, type Locator, type Page } from "@playwright/test"
import { reader, unauthorized } from "../session"
import { installMutationRecorder, installReadFixtures } from "./fixtures/api-fixtures"
import { expectExpectedHealth, expectHealthy, gotoReady, observePageHealth } from "./helpers/page-health"

/** 每个路由显式提供唯一就绪 Locator，禁止通用 selector 掩盖重复节点。 */
const publicRoutes: readonly { readonly path: string; readonly ready: (page: Page) => Locator }[] = [
  { path: "/", ready: (page) => page.locator("#hero-profile-name") },
  { path: "/?q=Edge", ready: (page) => page.getByRole("heading", { name: "“Edge”的搜索结果", level: 2 }) },
  { path: "/#blog-content", ready: (page) => page.getByRole("heading", { name: "最新文章", level: 2 }) },
  { path: "/articles", ready: (page) => page.getByRole("heading", { name: "最新文章", level: 2 }) },
  { path: "/articles/101", ready: (page) => page.getByRole("heading", { name: "在 Edge 中验证中文博客的完整阅读体验", level: 1 }) },
  { path: "/login", ready: (page) => page.getByRole("heading", { name: "登录", level: 1 }) },
]

for (const route of publicRoutes) {
  test(`生产公共路由 ${route.path} 可读且无异常`, async ({ page }) => {
    // Given: 导航前安装全部真实读取 fixture，并观察生产写请求。
    const health = observePageHealth(page)
    const mutations = await installMutationRecorder(page)
    await installReadFixtures(page)
    const ready = route.ready(page)

    // When: 使用 DOMContentLoaded 打开目标路由并等待唯一语义锚点。
    await gotoReady(page, route.path, ready)

    // Then: 页面唯一语义标题正确，且没有浏览器、网络或写入异常。
    await expect(ready).toBeVisible()
    if (route.path === "/articles") await expect(page).toHaveURL((url) => url.pathname === "/" && url.hash === "#home-results")
    if (route.path === "/") {
      await expect(page.locator(".public-hero")).toBeVisible()
      await expect(page.locator("#blog-content")).toBeHidden()
    } else if (route.path.startsWith("/?") || route.path.startsWith("/#") || route.path === "/articles") {
      await expect(page.locator(".public-hero")).toBeHidden()
      await expect(page.locator("#blog-content")).toBeVisible()
    }
    expect(mutations.requests).toEqual([])
    expectHealthy(health)
  })
}

const protectedRoutes = ["/author", "/author/articles", "/author/articles/101", "/author/articles/new", "/author/articles/101/edit", "/author/articles/101/edit?source=bookmark", "/author/taxonomy", "/author/ai", "/author/ai/runs/edge-run"] as const
for (const path of protectedRoutes) {
  for (const session of [null, reader]) {
    test(`${session ? "无权限账号回首页" : "匿名用户保留登录目标"}，访问 ${path} 不读取作者数据`, async ({ page }) => {
      const health = observePageHealth(page)
      const mutations = await installMutationRecorder(page)
      await installReadFixtures(page, { session })
      const reads: string[] = []
      page.on("request", request => {
        if (/^\/api\/v1\/(manage|runs|ai)\//.test(new URL(request.url()).pathname)) reads.push(request.url())
      })

      if (session) {
        await gotoReady(page, path, page.locator("#hero-profile-name"))
        await expect(page).toHaveURL("/")
        const navigation = page.getByRole("navigation", { name: "主要导航" })
        await expect(navigation.getByRole("link", { name: /个人设置/ })).toHaveAttribute("href", reader.settingsUrl)
        await expect(page.locator('[data-layout="author"]')).toHaveCount(0)
      } else {
        const login = page.getByRole("link", { name: "前往 IAM 登录" })
        await gotoReady(page, path, login)
        await expect(page).toHaveURL(path)
        await expect(login).toHaveAttribute("href", `/api/v1/auth/login?${new URLSearchParams({ returnTo: path })}`)
        await expect(page.getByRole("link", { name: "返回首页" })).toHaveAttribute("href", "/")
      }
      await expect(page.locator('a[href^="/author"], a[href^="/admin"]')).toHaveCount(0)
      await expect(page.getByTestId("save-article")).toHaveCount(0)
      expect(reads).toEqual([])
      expect(mutations.requests).toEqual([])
      if (session) expectHealthy(health)
      else expectExpectedHealth(health, { consoleErrors: [unauthorized] })
    })
  }
}

test("管理根路由与未来子路由使用独立不可用边界", async ({ page }) => {
  // Given: 两个管理地址都不需要公共读取。
  const health = observePageHealth(page)
  await installReadFixtures(page)
  for (const path of ["/admin", "/admin/future-route"] as const) {
    // When: 导航到管理域地址。
    const ready = page.getByRole("heading", { name: "管理后台暂不可用", level: 1 })
    await gotoReady(page, path, ready)
    // Then: 由 AdminUnavailable 接管，而不是公共 404。
    await expect(ready).toBeVisible()
    await expect(page.getByText("404", { exact: true })).toHaveCount(0)
  }
  expectHealthy(health)
})

const legacyTruthTable: readonly { readonly from: string; readonly to: string; readonly ready: (page: Page) => Locator }[] = [
  { from: "/main", to: "/", ready: (page) => page.locator("#hero-profile-name") },
  { from: "/article/101", to: "/articles/101", ready: (page) => page.getByRole("heading", { name: "在 Edge 中验证中文博客的完整阅读体验", level: 1 }) },
  { from: "/writeBlog", to: "/", ready: (page) => page.locator("#hero-profile-name") },
  { from: "/writeBlog?id=101", to: "/", ready: (page) => page.locator("#hero-profile-name") },
]
for (const route of legacyTruthTable) {
  test(`旧地址 ${route.from} 按真值表规范化`, async ({ page }) => {
    // Given: 旧详情重定向仍使用确定性读取 fixture。
    const health = observePageHealth(page)
    await installReadFixtures(page)
    const ready = route.ready(page)
    // When: 打开旧地址。
    await gotoReady(page, route.from, ready)
    // Then: URL 与唯一稳定标题均符合映射。
    await expect(page).toHaveURL(route.to)
    await expect(ready).toBeVisible()
    expectHealthy(health)
  })
}

for (const path of ["/article/not-a-number", "/article/0", "/writeBlog?id=broken", "/writeBlog?id=0"] as const) {
  test(`畸形旧文章标识 ${path} 留在原路由`, async ({ page }) => {
    // Given: 页面不应发起文章详情请求。
    const health = observePageHealth(page)
    await installReadFixtures(page)
    const ready = page.getByRole("heading", { name: "文章标识无效", level: 1 })
    // When: 打开畸形旧地址。
    await gotoReady(page, path, ready)
    // Then: 稳定 INVALID_ARTICLE_ID 表面出现且 URL 不被改写。
    await expect(page).toHaveURL(path)
    await expect(ready).toBeVisible()
    expectHealthy(health)
  })
}

test("未知公共路径呈现公共 404", async ({ page }) => {
  // Given: 捕获所有页面异常。
  const health = observePageHealth(page)
  await installReadFixtures(page)
  const ready = page.getByRole("heading", { name: "这里没有你要找的页面", level: 1 })
  // When: 打开未知公共地址。
  await gotoReady(page, "/missing-public-page", ready)
  // Then: 公共 404 明确可见。
  await expect(ready).toBeVisible()
  await expect(page.getByText("404", { exact: true })).toBeVisible()
  expectHealthy(health)
})
