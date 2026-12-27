import { Buffer } from "node:buffer"
import { expect, test, type Page } from "@playwright/test"
import type { Article, Problem } from "../../src/request/generated"
import { zArticleCreate } from "../../src/request/generated/zod.gen"
import { installAuthorFixture } from "./author/fixture"
import { blogOrigin } from "./https"
import { author, expectSessionRequest, iamLogout, installLogout, logoutPath } from "./session"

/** 受控本地 API 根地址，与运行时配置一致。 */
const API_ROOT = blogOrigin
/** 正文图片稳定测试标识。 */
const IMAGE_ID = "0123456789abcdef0123456789abcdef"
/** 正文图片规范远程地址。 */
const IMAGE_PATH = `/media/article-images/${IMAGE_ID}.png`
/** 可被 Edge 解码的 1×1 PNG 媒体字节。 */
const PNG_BYTES = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=", "base64")
/** 可被 Edge 解码的 1×1 JPEG 媒体字节。 */
const JPEG_BYTES = Buffer.from("/9j/4AAQSkZJRgABAQAAAQABAAD/2wBDAP//////////////////////////////////////////////////////////////////////////////////////2wBDAf//////////////////////////////////////////////////////////////////////////////////////wAARCAABAAEDASIAAhEBAxEB/8QAFQABAQAAAAAAAAAAAAAAAAAAAAX/xAAUEAEAAAAAAAAAAAAAAAAAAAAA/9oADAMBAAIQAxAAAAEf/8QAFBABAAAAAAAAAAAAAAAAAAAAAP/aAAgBAQABBQJ//8QAFBEBAAAAAAAAAAAAAAAAAAAAAP/aAAgBAwEBPwF//8QAFBEBAAAAAAAAAAAAAAAAAAAAAP/aAAgBAgEBPwF//8QAFBABAAAAAAAAAAAAAAAAAAAAAP/aAAgBAQAGPwJ//8QAFBABAAAAAAAAAAAAAAAAAAAAAP/aAAgBAQABPyF//9oADAMBAAIAAwAAABD/xAAUEQEAAAAAAAAAAAAAAAAAAAAA/9oACAEDAQE/EH//xAAUEQEAAAAAAAAAAAAAAAAAAAAA/9oACAECAQE/EH//xAAUEAEAAAAAAAAAAAAAAAAAAAAA/9oACAEBAAE/EH//2Q==", "base64")

/** Edge 验收场景开关与网络观察结果。 */
type ApiScenario = {
  readonly uploadFails?: boolean
  readonly saveFails?: boolean
  readonly deleteFails?: boolean
  readonly requests: { uploads: number; deletes: string[]; articleBodies: unknown[]; multipartHeaders: string[] }
}

/** 为写作台安装可观测的受控本地 API。 */
async function installApi(page: Page, scenario: ApiScenario): Promise<void> {
  await installAuthorFixture(page)
  await page.route(url => url.origin === API_ROOT && /^\/(?:api\/v1\/(?:manage|article-images)|media\/article-images)\//.test(url.pathname), async (route) => {
    const request = route.request()
    const url = new URL(request.url())
    if (url.pathname.startsWith("/api/")) await expectSessionRequest(request)
    if (url.pathname === "/api/v1/manage/article-types") {
      await route.fulfill({ json: { items: [{ id: 1, name: "工程笔记", image: null, menu: 1, version: 1, createdAt: "2026-07-13T00:00:00Z", updatedAt: null }], page: { number: 1, size: 100, totalItems: 1, totalPages: 1 } } })
      return
    }
    if (url.pathname === "/api/v1/manage/tags") {
      await route.fulfill({ json: { items: [{ id: 1, name: "Vue", version: 1, createdAt: "2026-07-13T00:00:00Z", updatedAt: null }], page: { number: 1, size: 100, totalItems: 1, totalPages: 1 } } })
      return
    }
    if (url.pathname === "/api/v1/manage/article-images" && request.method() === "POST") {
      scenario.requests.uploads += 1
      scenario.requests.multipartHeaders.push(request.headers()["content-type"] ?? "")
      if (scenario.uploadFails) {
        await route.fulfill({ status: 500, json: { detail: "受控图片上传失败" } })
        return
      }
      await route.fulfill({ status: 201, json: { id: IMAGE_ID, storageKey: `${IMAGE_ID}.png`, url: IMAGE_PATH, mediaType: "png", byteSize: 4, width: 1, height: 1, status: "pending", expiresAt: "2026-07-14T00:00:00Z" } })
      return
    }
    if (url.pathname === "/api/v1/manage/articles" && request.method() === "POST") {
      const body = request.postDataJSON() as Record<string, unknown>
      scenario.requests.articleBodies.push(body)
      if (scenario.saveFails) {
        await route.fulfill({ status: 400, json: { detail: "受控文章保存失败" } })
        return
      }
      await route.fulfill({ status: 201, json: {
        id: 101,
        author: { nickname: author.user.nickname, avatarUrl: author.user.avatarUrl },
        title: typeof body["title"] === "string" && body["title"].length > 0 ? body["title"] : "Edge 测试文章",
        slug: typeof body["slug"] === "string" && /^[a-z0-9]+(?:-[a-z0-9]+)*$/.test(body["slug"]) ? body["slug"] : "edge-test-article",
        digest: typeof body["digest"] === "string" && body["digest"].length > 0 ? body["digest"] : "Edge 测试摘要",
        content: typeof body["content"] === "string" && body["content"].length > 0 ? body["content"] : "Edge 测试正文",
        articleTypeId: 1,
        articleType: { id: 1, name: "工程笔记", image: null },
        tagIds: [1],
        status: body["status"] === 2 ? 2 : 1,
        support: 0,
        comment: 0,
        visited: 0,
        version: 1,
        createdAt: "2026-07-14T00:00:00Z",
        updatedAt: null,
      } satisfies Article })
      return
    }
    if (url.pathname === `/api/v1/article-images/${IMAGE_ID}` && request.method() === "DELETE") {
      scenario.requests.deletes.push(url.pathname)
      await route.fulfill(scenario.deleteFails ? { status: 500, json: { detail: "由服务端 TTL 兜底清理" } } : { status: 204 })
      return
    }
    if (url.pathname.startsWith("/media/article-images/") && request.method() === "GET") {
      if (url.pathname.endsWith(".png")) {
        await route.fulfill({ status: 200, contentType: "image/png", body: PNG_BYTES })
        return
      }
      if (url.pathname.endsWith(".jpg")) {
        await route.fulfill({ status: 200, contentType: "image/jpeg", body: JPEG_BYTES })
        return
      }
    }
    await route.fulfill({ status: 404, json: { detail: "未配置的受控接口" } })
  })
}

/** 创建独立可变观察器，变更是测试记录的唯一职责。 */
function scenario(options: Omit<ApiScenario, "requests"> = {}): ApiScenario {
  return { ...options, requests: { uploads: 0, deletes: [], articleBodies: [], multipartHeaders: [] } }
}

test("Edge 上传 JPEG 后写入远程 URL，保存成功不删除", async ({ page }) => {
  // Given: 上传与文章保存均成功的受控 API。
  const api = scenario()
  const browserErrors: string[] = []
  page.on("console", (message) => { if (message.type() === "error") browserErrors.push(`console: ${message.text()}`) })
  page.on("pageerror", (error) => { browserErrors.push(`pageerror: ${error.message}`) })
  page.on("requestfailed", (request) => { browserErrors.push(`requestfailed: ${request.method()} ${request.url()}`) })
  await installApi(page, api)
  await page.goto("/author/articles/new")
  await page.getByTestId("article-title").fill("Edge 图片保存验收")
  await page.getByTestId("article-slug").fill("edge-test-article")
  await page.getByRole("combobox").click()
  await page.getByRole("option", { name: "工程笔记", exact: true }).click()
  await page.getByRole("checkbox", { name: "Vue", exact: true }).check()
  const editor = page.getByRole("textbox").last()
  const original = await editor.textContent()

  // When: 通过真实文件输入选择 JPEG 并保存文章。
  await page.locator('input[type="file"]').first().setInputFiles("public/images/hero-starry.jpg")
  const uploadedImage = page.getByTestId("markdown-layout").locator(`img[src="${API_ROOT}${IMAGE_PATH}"]`)
  await expect.poll(() => uploadedImage.evaluate((image) => image instanceof HTMLImageElement && image.complete && image.naturalWidth > 0)).toBe(true)
  await page.getByTestId("save-article").click()
  await expect(page.getByText("文章已保存").first()).toBeVisible()
  await expect(page).toHaveURL(/\/author\/articles\/101\/edit$/)
  await expect(page.getByTestId("article-title")).toHaveValue("Edge 图片保存验收")
  await page.screenshot({ path: "../.omo/evidence/task-9-edge-upload-save.png", fullPage: true })
  await page.getByRole("link", { name: "新建文章", exact: true }).click()
  await expect(page.getByTestId("article-title")).toHaveValue("")
  await expect(page.getByRole("checkbox", { name: "Vue", exact: true })).not.toBeChecked()

  // Then: 浏览器生成 multipart boundary，Markdown 合同不增加图片字段。
  expect(original).not.toContain(IMAGE_PATH)
  expect(api.requests.multipartHeaders[0]).toMatch(/^multipart\/form-data; boundary=/)
  expect(api.requests.articleBodies[0]).toMatchObject({ content: expect.stringContaining(`${API_ROOT}${IMAGE_PATH}`), articleTypeId: 1, tagIds: [1], slug: "edge-test-article", status: 1 })
  expect(api.requests.articleBodies[0]).not.toHaveProperty("images")
  expect(api.requests.articleBodies[0]).toMatchObject({ digest: "Edge 图片保存验收" })
  expect(api.requests.deletes).toEqual([])
  expect(browserErrors).toEqual([])
})

test("保存期间不能离开或退出，保存失败后保留原草稿", async ({ page }) => {
  await installApi(page, scenario())
  const logouts: string[] = []
  page.on("request", request => { if (new URL(request.url()).pathname === logoutPath) logouts.push(request.url()) })
  const started = Promise.withResolvers<void>()
  const finish = Promise.withResolvers<void>()
  await page.route(`${API_ROOT}/api/v1/manage/articles`, async route => {
    await expectSessionRequest(route.request())
    expect(route.request().method()).toBe("POST")
    const draft = zArticleCreate.parse(route.request().postDataJSON())
    expect(draft).toMatchObject({ title: "未提交的标题", slug: "existing-slug", content: "待保存正文", status: 1 })
    started.resolve()
    await finish.promise
    await route.fulfill({ status: 409, contentType: "application/problem+json", json: {
      type: "https://scyg.blog/problems/already_exists", title: "资源冲突", status: 409, detail: "链接名冲突",
      instance: "/api/v1/manage/articles", requestId: "save-conflict", errors: {},
    } satisfies Problem })
  })
  await page.goto("/author/articles/new")
  await page.getByTestId("article-title").fill("未提交的标题")
  await page.getByTestId("article-slug").fill("existing-slug")
  await page.getByRole("textbox").last().fill("待保存正文")
  await expect(page.getByTestId("markdown-layout")).toContainText("待保存正文")
  await page.getByRole("combobox").click()
  await page.getByRole("option", { name: "工程笔记", exact: true }).click()
  await page.getByTestId("save-article").click()
  await started.promise
  await page.getByRole("link", { name: "分类与标签" }).click()
  await expect(page.getByText("请等待保存结束后再离开页面").first()).toBeVisible()
  await expect(page).toHaveTitle(/新建文章/)
  await page.getByRole("button", { name: "退出登录" }).click()
  await expect(page.getByText("请等待保存或图片上传结束").first()).toBeVisible()
  await expect(page).toHaveURL(/\/author\/articles\/new$/)
  expect(logouts).toEqual([])
  finish.resolve()
  await expect(page.getByText("文章保存冲突").first()).toBeVisible()
  await expect(page.getByTestId("article-title")).toHaveValue("未提交的标题")
  await expect(page.getByTestId("markdown-layout")).toContainText("待保存正文")
  await page.getByRole("link", { name: "分类与标签" }).click()
  await expect(page).toHaveURL(/\/author\/taxonomy$/)
})

test("字典页创建结果不明时显示提交名称，重新读取不重放写入", async ({ page }) => {
  await installApi(page, scenario())
  let writes = 0
  let reads = 0
  await page.route(`${API_ROOT}/api/v1/manage/tags**`, async route => {
    await expectSessionRequest(route.request())
    if (route.request().method() === "POST") {
      writes++
      await route.fulfill({ status: 503, json: { detail: "服务暂时不可用" } })
      return
    }
    reads++
    if (reads === 2) {
      await route.fulfill({ status: 503, json: { detail: "未能读取字典" } })
      return
    }
    await route.fallback()
  })
  await page.goto("/author/taxonomy")
  await page.getByTestId("create-tag").click()
  await page.getByTestId("tag-name").fill("  写作笔记  ")
  await page.getByTestId("submit-create-tag").click()
  const alert = page.getByTestId("taxonomy-read-error")
  await expect(alert).toContainText("标签“写作笔记”")
  await alert.getByRole("button", { name: "重新读取" }).click()
  await expect(alert).toHaveCount(0)
  expect(reads).toBe(3)
  expect(writes).toBe(1)
})

test("字典页改名遇到版本冲突，获取最新名称并重新确认后才提交", async ({ page }) => {
  await installApi(page, scenario())
  const versions: string[] = []
  await page.route(`${API_ROOT}/api/v1/manage/article-types**`, async route => {
    const request = route.request()
    await expectSessionRequest(request)
    const item = {
      id: 1, image: null, menu: 1, createdAt: "2026-07-13T00:00:00Z", updatedAt: null,
      name: versions.length ? "新的分类名" : "工程笔记", version: versions.length + 1,
    }
    if (request.method() === "GET") {
      await route.fulfill({ json: { items: [item], page: { number: 1, size: 100, totalItems: 1, totalPages: 1 } } })
      return
    }
    expect(request.method()).toBe("PATCH")
    versions.push(request.headers()["if-match"] ?? "")
    if (versions.length === 1) await route.fulfill({ status: 412, json: { detail: "版本已变化" } })
    else await route.fulfill({ json: { ...item, version: 3, name: request.postDataJSON().name } })
  })
  await page.goto("/author/taxonomy")
  await page.getByRole("button", { name: "修改分类“工程笔记”" }).click()
  const input = page.getByTestId("taxonomy-update-article-type-name")
  const submit = page.getByTestId("submit-taxonomy-update")
  await input.fill("技术")
  await submit.click()
  await expect(input).toHaveValue("新的分类名")
  await expect(submit).toBeDisabled()
  expect(versions).toEqual(['"1"'])
  await input.fill("技术笔记")
  await submit.click()
  await expect(page.getByRole("button", { name: "修改分类“技术笔记”" })).toBeVisible()
  expect(versions).toEqual(['"1"', '"2"'])
})

test("Edge 上传失败保持正文不变", async ({ page }) => {
  // Given: 图片上传返回受控失败。
  const api = scenario({ uploadFails: true })
  await installApi(page, api)
  await page.goto("/author/articles/new")
  const editor = page.getByRole("textbox").last()
  const original = await editor.textContent()
  // When: 选择 PNG 文件。
  await page.locator('input[type="file"]').first().setInputFiles({ name: "upload-failure.png", mimeType: "image/png", buffer: PNG_BYTES })
  // Then: 失败反馈为中文且受控正文未变化。
  await expect(page.getByText("图片上传失败").first()).toBeVisible()
  if (original === null) throw new Error("未读取到上传前的正文")
  await expect(editor).toHaveText(original)
  await page.screenshot({ path: "../.omo/evidence/task-9-edge-upload-failure.png", fullPage: true })
})

test("Edge 保存失败与离页均按 id 取消，DELETE 失败由 TTL 兜底", async ({ page }) => {
  // Given: 上传成功、文章保存失败且取消接口失败的受控 API。
  const api = scenario({ saveFails: true, deleteFails: true })
  await installApi(page, api)
  await page.goto("/author/articles/new")
  await page.getByTestId("article-title").fill("Edge 图片保存失败验收")
  await page.getByTestId("article-slug").fill("edge-image-save-failure")
  await page.getByRole("combobox").click()
  await page.getByRole("option", { name: "工程笔记", exact: true }).click()
  await page.locator('input[type="file"]').first().setInputFiles({ name: "save-failure.png", mimeType: "image/png", buffer: PNG_BYTES })
  await expect(page.getByTestId("markdown-layout").locator(`img[src="${API_ROOT}${IMAGE_PATH}"]`)).toBeAttached()
  await page.getByTestId("save-article").click()
  // When: 保存失败触发取消，随后离开页面验证取消集合已收敛。
  await expect(page.getByText("保存失败").first()).toBeVisible()
  await expect(page.getByText("临时图片将由服务端过期清理").first()).toBeVisible()
  await expect.poll(() => api.requests.deletes.length).toBe(1)
  await page.getByRole("link", { name: "SCYG 写作台" }).click()
  // Then: 仅按稳定 id 删除一次，失败项留给服务端 TTL，不发生重复取消。
  expect(api.requests.deletes).toEqual([`/api/v1/article-images/${IMAGE_ID}`])
  await page.screenshot({ path: "../.omo/evidence/task-9-edge-save-failure-cleanup.png", fullPage: true })
})

test("退出前使用原会话取消尚未保存的图片，随后清除凭据", async ({ page }) => {
  const api = scenario()
  await installApi(page, api)
  await installLogout(page)
  await page.goto("/author/articles/new")
  await page.locator('input[type="file"]').first().setInputFiles("public/images/hero-starry.jpg")
  await expect(page.getByTestId("markdown-layout").locator(`img[src="${API_ROOT}${IMAGE_PATH}"]`)).toBeAttached()
  const removed = page.waitForRequest(request => request.method() === "DELETE")
  const writes: string[] = []
  page.on("request", request => { if (request.method() !== "GET") writes.push(new URL(request.url()).pathname) })
  await page.getByRole("button", { name: "退出登录" }).click()
  await expectSessionRequest(await removed)
  await expect(page).toHaveURL(iamLogout)
  expect(writes).toEqual([`/api/v1/article-images/${IMAGE_ID}`, logoutPath])
  await page.getByRole("link", { name: "返回博客" }).click()
  await expect(page).toHaveURL("/")
  await expect(page.getByRole("link", { name: "登录", exact: true })).toBeVisible()
  expect(await page.evaluate(() => localStorage.getItem("scyg.auth.session"))).toBeNull()
  expect(api.requests.deletes).toEqual([`/api/v1/article-images/${IMAGE_ID}`])
})

test("Edge 未保存离页按 id 取消待提交图片", async ({ page }) => {
  // Given: 图片已上传但文章尚未保存。
  const api = scenario()
  await installApi(page, api)
  await page.goto("/author/articles/new")
  await page.locator('input[type="file"]').first().setInputFiles("public/images/hero-starry.jpg")
  await expect(page.getByTestId("markdown-layout").locator(`img[src="${API_ROOT}${IMAGE_PATH}"]`)).toBeAttached()
  // When: 用户直接离开写作台。
  await page.getByRole("link", { name: "SCYG 写作台" }).click()
  // Then: 卸载生命周期按响应 id 发出一次取消。
  await expect.poll(() => api.requests.deletes).toEqual([`/api/v1/article-images/${IMAGE_ID}`])
})
