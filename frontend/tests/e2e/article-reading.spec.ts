import { expect, test } from "@playwright/test"
import { installReadFixtures } from "./t13/fixtures/api-fixtures"
import { expectHealthy, gotoReady, observePageHealth, settleVisualState } from "./t13/helpers/page-health"

const title = "在 Edge 中验证中文博客的完整阅读体验"
const paragraph = "阅读页面应让内容尽早进入视线。标题、元信息与正文沿同一条起始线排列，章节之间保留清楚的距离；辅助导航留在侧边，不打断段落。"
const longMarkdown = `# ${title}

这是文章开头，标题和正文之间没有重复的封面或装饰卡片。

> 先确认信息层次，再检查真实的长文、代码和表格。

## 阅读与排版

${Array.from({ length: 8 }, () => paragraph).join("\n\n")}

## 代码与数据

\`\`\`ts
const source = "${"bounded_".repeat(40)}"
console.log(source)
\`\`\`

| 项目 | 说明 |
| --- | --- |
| 正文 | 保持舒适的阅读宽度 |
| 目录 | 跟随滚动并避开导航 |

## 文章中的图片

![星空示意图](/images/hero-starry.jpg)

${paragraph}
`

for (const theme of ["night", "sky"] as const) {
  test(`reads a continuous article canvas and navigates chapters in ${theme}`, async ({ page }, testInfo) => {
    await page.addInitScript(value => localStorage.setItem("scyg-blog-theme", value), theme)
    await page.emulateMedia({ reducedMotion: "reduce" })
    await installReadFixtures(page, { detailMarkdown: longMarkdown })
    const health = observePageHealth(page)
    await gotoReady(page, "/articles/101", page.getByRole("heading", { name: title, level: 1 }))
    const body = page.getByRole("region", { name: "文章正文" })
    const catalog = page.getByRole("complementary", { name: "文章目录" })
    const panel = page.getByTestId("article-catalog-panel")
    await expect(catalog).toBeVisible()
    await expect(page.getByTestId("markdown-layout").getByRole("complementary")).toHaveCount(0)
    const panelTop = await panel.evaluate(element => element.getBoundingClientRect().top)
    await expect(page.locator("h1")).toHaveCount(1)
    await expect(page.locator(".public-short-hero, [data-testid=category-image]")).toHaveCount(0)
    await expect(body.getByText("这是文章开头", { exact: false })).toBeInViewport()
    const geometry = await page.evaluate(() => {
      const canvas = document.querySelector("[data-layout]")!
      const header = document.querySelector("header[data-state]")!
      const preview = document.querySelector(".md-editor-preview")!
      return { canvas: getComputedStyle(canvas).backgroundColor, header: getComputedStyle(header).backgroundColor, width: preview.getBoundingClientRect().width, catalogWidth: document.querySelector('[aria-label="文章目录"]')!.getBoundingClientRect().width, overflow: document.documentElement.scrollWidth > innerWidth }
    })
    expect(geometry.header).toBe(geometry.canvas)
    expect(geometry.width).toBeLessThanOrEqual(801)
    expect(geometry.width).toBeGreaterThan(600)
    expect(geometry.catalogWidth).toBeLessThanOrEqual(225)
    expect(geometry.overflow).toBe(false)
    await settleVisualState(page)
    await page.screenshot({ path: testInfo.outputPath(`reading-${theme}.png`), animations: "disabled" })

    const scrollFinished = page.evaluate(() => new Promise<void>((resolve, reject) => {
      const timeout = window.setTimeout(() => reject(new Error("Catalog scroll did not finish")), 10_000)
      document.addEventListener("scrollend", () => { clearTimeout(timeout); resolve() }, { once: true })
    }))
    await catalog.getByText("代码与数据", { exact: true }).click()
    await scrollFinished
    const target = body.getByRole("heading", { name: "代码与数据", exact: true })
    await expect(target).toBeInViewport()
    const targetTop = await body.evaluate(region => Array.from(region.querySelectorAll("h2")).find(element => element.textContent === "代码与数据")!.getBoundingClientRect().top)
    expect(targetTop).toBeGreaterThanOrEqual(72)
    await expect(catalog).toBeInViewport()
    await expect(catalog.locator(".md-editor-catalog-active")).toHaveText("代码与数据")
    expect(await panel.evaluate(element => element.getBoundingClientRect().top)).toBeCloseTo(panelTop, 0)
    await expect(body.locator("pre")).toBeVisible()
    const codeWidth = await body.evaluate(region => ({ width: region.querySelector("pre")!.getBoundingClientRect().width, parent: region.getBoundingClientRect().width }))
    expect(codeWidth.width).toBeLessThanOrEqual(codeWidth.parent)
    const codeBackground = await body.evaluate(region => ({ block: getComputedStyle(region.querySelector("pre")!).backgroundColor, code: getComputedStyle(region.querySelector("pre code")!).backgroundColor }))
    expect(codeBackground.code).toBe(codeBackground.block)
    const tableBackground = await body.evaluate(region => ({ table: getComputedStyle(region.querySelector("table")!).backgroundColor, row: getComputedStyle(region.querySelector("table tbody tr")!).backgroundColor }))
    expect(tableBackground.row).toBe(tableBackground.table)
    await page.screenshot({ path: testInfo.outputPath(`chapter-${theme}.png`), animations: "disabled" })
    await page.getByRole("button", { name: theme === "night" ? "切换到蓝天主题" : "切换到夜空主题" }).click()
    const preview = body.locator(".md-editor")
    if (theme === "night") await expect(preview).not.toHaveClass(/md-editor-dark/)
    else await expect(preview).toHaveClass(/md-editor-dark/)
    await expect(body.locator("pre")).not.toHaveCSS("background-color", codeBackground.block)
    await page.evaluate(() => window.scrollTo({ top: document.documentElement.scrollHeight, behavior: "instant" }))
    await expect(panel).toBeInViewport()
    expect(await panel.evaluate(element => element.getBoundingClientRect().top)).toBeCloseTo(panelTop, 0)
    await page.screenshot({ path: testInfo.outputPath(`footer-catalog-${theme === "night" ? "sky" : "night"}.png`), animations: "disabled" })
    expectHealthy(health)
  })

  test(`scrolls an overflowing page catalog independently in ${theme}`, async ({ page }, testInfo) => {
    await page.addInitScript(value => localStorage.setItem("scyg-blog-theme", value), theme)
    await page.emulateMedia({ reducedMotion: "reduce" })
    await installReadFixtures(page, { detailMarkdown: Array.from({ length: 50 }, (_, index) => `## 章节 ${index + 1}\n\n${paragraph}`).join("\n\n") })
    await gotoReady(page, "/articles/101", page.getByRole("heading", { name: title, level: 1 }))
    const panel = page.getByTestId("article-catalog-panel")
    await expect(panel).toBeVisible()
    const initial = await panel.evaluate(element => ({ page: scrollY, client: element.clientHeight, content: element.scrollHeight }))
    expect(initial.content).toBeGreaterThan(initial.client)
    const innerScrolled = page.evaluate(() => new Promise<void>((resolve, reject) => {
      const element = document.querySelector<HTMLElement>('[data-testid="article-catalog-panel"]')!
      const timeout = setTimeout(() => reject(new Error("Catalog did not scroll")), 10_000)
      element.addEventListener("scroll", () => { clearTimeout(timeout); resolve() }, { once: true })
    }))
    await panel.hover()
    await page.mouse.wheel(0, 600)
    await innerScrolled
    expect(await panel.evaluate(element => element.scrollTop)).toBeGreaterThan(0)
    expect(await page.evaluate(() => scrollY)).toBe(initial.page)
    const chapter = panel.getByText("章节 25", { exact: true })
    await expect(page.getByRole("region", { name: "文章正文" }).getByRole("heading", { name: "章节 25", exact: true })).toBeAttached()
    await chapter.scrollIntoViewIfNeeded()
    await chapter.click()
    await expect(panel.locator(".md-editor-catalog-active")).toHaveText("章节 25")
    await expect(page.getByRole("region", { name: "文章正文" }).getByRole("heading", { name: "章节 25", exact: true })).toBeInViewport()
    await page.screenshot({ path: testInfo.outputPath(`long-catalog-${theme}.png`), animations: "disabled" })
  })

  test(`centers a short article without an empty catalog in ${theme}`, async ({ page }, testInfo) => {
    await page.addInitScript(value => localStorage.setItem("scyg-blog-theme", value), theme)
    await installReadFixtures(page, { detailMarkdown: `# ${title}\n\n短文直接开始阅读，不需要预留空目录。` })
    await gotoReady(page, "/articles/101", page.getByRole("heading", { name: title, level: 1 }))
    await expect(page.locator("h1")).toHaveCount(1)
    await expect(page.getByRole("complementary", { name: "文章目录" })).toHaveCount(0)
    await expect(page.getByRole("region", { name: "文章正文" })).toBeInViewport()
    await page.screenshot({ path: testInfo.outputPath(`short-${theme}.png`), animations: "disabled" })
    await page.getByRole("link", { name: "返回文章列表", exact: true }).click()
    await expect(page).toHaveURL(url => url.pathname === "/" && url.hash === "#home-results")
    await expect(page.getByRole("heading", { name: "最新文章", level: 2 })).toBeVisible()
  })
}
