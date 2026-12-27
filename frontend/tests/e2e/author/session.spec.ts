import { expect, test } from "@playwright/test"
import { author, expectSessionRequest, mePath, rejectSession, unauthorized } from "../session"
import { expectExpectedHealth, expectHealthy, gotoReady, observePageHealth } from "../t13/helpers/page-health"
import { installAuthorFixture } from "./fixture"

const categories = "/api/v1/manage/article-types"
const tags = "/api/v1/manage/tags"

test("作者字典读取和刷新携带本站会话，切到新文章后允许保存", async ({ page }) => {
  const health = observePageHealth(page)
  await installAuthorFixture(page)
  const heading = page.getByRole("heading", { name: "文章分类", level: 2 })
  for (const action of ["打开", "刷新"]) {
    const requests = [categories, tags].map(path => page.waitForRequest(request =>
      new URL(request.url()).pathname === path && request.method() === "GET"))
    if (action === "打开") await gotoReady(page, "/author/taxonomy", heading)
    else await page.reload()
    for (const request of await Promise.all(requests)) await expectSessionRequest(request)
    await expect(heading).toBeVisible()
    await expect(page.getByText("Vue 3", { exact: true })).toBeVisible()
  }
  await page.getByRole("link", { name: "新建文章", exact: true }).click()
  await expect(page).toHaveURL("/author/articles/new")
  await expect(page.getByRole("heading", { name: "新建文章", level: 1 })).toBeVisible()
  await expect(page.getByTestId("save-article")).toBeEnabled()
  expectHealthy(health)
})

for (const status of [401, 403] as const) {
  test(`分类读取 ${status} 取消同组标签读取，${status === 401 ? "失效会话不能再读字典" : "权限不足仍保留登录"}`, async ({ page }) => {
    const health = observePageHealth(page)
    await installAuthorFixture(page)
    await gotoReady(page, "/author/taxonomy", page.getByRole("heading", { name: "文章分类", level: 2 }))
    await expect(page.getByText("Vue 3", { exact: true })).toBeVisible()
    expect(await page.evaluate(() => sessionStorage.getItem("scyg.ai.author.subject"))).toBe(author.user.id)
    const tagsPending = Promise.withResolvers<void>()
    const requests: string[] = []
    await page.route(url => url.pathname === tags, async route => {
      await expectSessionRequest(route.request())
      requests.push(tags)
      // 保留在途读取，等待真实组件取消请求。
      tagsPending.resolve()
    })
    await page.route(url => url.pathname === categories, async route => {
      await expectSessionRequest(route.request())
      await tagsPending.promise
      requests.push(categories)
      await rejectSession(route, status)
    })
    const restored = status === 403 ? page.waitForResponse(mePath) : undefined
    await page.getByRole("link", { name: "新建文章", exact: true }).click()
    const canceledTags = /^GET https:\/\/blog\.localhost:4173\/api\/v1\/manage\/tags\?pageSize=100&page=1 net::ERR_ABORTED$/
    await expect.poll(() => health.failedRequests).toEqual([expect.stringMatching(canceledTags)])
    if (status === 401) {
      await expect(page.getByText("登录会话已过期，请重新登录")).toBeVisible()
      await expect(page.getByTestId("save-article")).toHaveCount(0)
      await expect(page.getByRole("link", { name: "分类与标签", exact: true })).toHaveCount(0)
      await page.goBack()
      await expect(page).toHaveURL("/author/taxonomy")
      await expect(page.getByRole("link", { name: "前往 IAM 登录" })).toHaveAttribute("href", "/api/v1/auth/login?returnTo=%2Fauthor%2Ftaxonomy")
      await expect(page.getByRole("heading", { name: "文章分类", level: 2 })).toHaveCount(0)
      await page.getByRole("link", { name: "SCYG 写作台" }).click()
      await expect(page.getByRole("link", { name: "登录", exact: true })).toBeVisible()
      expect(await page.evaluate(() => sessionStorage.getItem("scyg.ai.author.subject"))).toBeNull()
    } else {
      expect((await restored)?.status()).toBe(200)
      await expect(page.getByRole("heading", { name: "写作台加载失败", level: 2 })).toBeVisible()
      await expect(page.getByTestId("retry-editor-init")).toBeEnabled()
      await page.getByRole("link", { name: "SCYG 写作台" }).click()
      await expect(page.getByRole("link", { name: /个人设置/ })).toBeVisible()
      expect(await page.evaluate(() => sessionStorage.getItem("scyg.ai.author.subject"))).toBe(author.user.id)
    }
    expect(requests).toEqual([tags, categories])
    expectExpectedHealth(health, {
      consoleErrors: [status === 401 ? unauthorized : /^Failed to load resource: the server responded with a status of 403 \(Forbidden\)$/],
      failedRequests: [canceledTags],
    })
  })
}
