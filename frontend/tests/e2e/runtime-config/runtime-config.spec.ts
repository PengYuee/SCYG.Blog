import { expect, test } from "@playwright/test"
import { blogOrigin } from "../https"
import { installReadFixtures } from "../t13/fixtures/api-fixtures"

const businessPath = /\/api\/v1\//

test("uses config.json for every public business request", async ({ page }) => {
  // Given: 生产预览返回真实 config.json，后端读取由确定性 fixture 接管。
  const businessRequests: string[] = []
  page.on("request", (request) => {
    if (businessPath.test(new URL(request.url()).pathname)) businessRequests.push(request.url())
  })
  await installReadFixtures(page)

  // When: 用户进入公共首页并等待文章内容。
  await page.goto("/")
  await page.getByRole("button", { name: "进入内容区" }).click()
  await expect(page.getByText("在 Edge 中验证中文博客的完整阅读体验").first()).toBeVisible()

  // Then: 文章和会话走同一个 HTTPS 入口，不直连其他来源。
  expect(new URL(page.url()).origin).toBe(blogOrigin)
  expect(businessRequests.map(url => new URL(url).pathname)).toEqual(expect.arrayContaining(["/api/v1/articles", "/api/v1/auth/me"]))
  expect(businessRequests.every(url => new URL(url).origin === blogOrigin)).toBe(true)
})

test("rejects another HTTPS origin before loading the session or public data", async ({ page }) => {
  const requests: string[] = []
  page.on("request", request => { if (businessPath.test(request.url())) requests.push(request.url()) })
  await page.route("**/config.json", route => route.fulfill({ json: { serverUrl: "https://elsewhere.invalid/" } }))
  await page.goto("/")
  await expect(page.getByRole("alert")).toHaveText("运行时配置加载失败，请检查 config.json 后重试。")
  expect(requests).toEqual([])
})

test("blocks application import and business requests when config fails", async ({ page }) => {
  // Given: config.json 在应用启动边界返回失败。
  const businessRequests: string[] = []
  page.on("request", (request) => {
    if (businessPath.test(new URL(request.url()).pathname)) businessRequests.push(request.url())
  })
  await page.route("**/config.json", async (route) => route.fulfill({ status: 500, body: "invalid" }))

  // When: 用户打开生产预览。
  await page.goto("/")

  // Then: 稳定中文告警可见，且没有任何业务请求。
  await expect(page.getByRole("alert")).toHaveText("运行时配置加载失败，请检查 config.json 后重试。")
  expect(businessRequests).toEqual([])
})
