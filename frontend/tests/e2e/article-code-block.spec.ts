import { expect, test } from "@playwright/test"
import { installReadFixtures } from "./t13/fixtures/api-fixtures"

for (const theme of ["night", "sky"] as const) {
  test(`renders readable, scrollable code with folding and line numbers in ${theme}`, async ({ page }, testInfo) => {
    // Given: a real article preview with multiple lines and a line wider than the code area.
    const source = `const chapters = [
  { id: 1, title: "页面结构" },
  { id: 2, title: "标题层级" },
]
const label = "${"chapter_".repeat(30)}"
console.log(chapters, label)`
    await page.addInitScript(value => localStorage.setItem("scyg-blog-theme", value), theme)
    await page.emulateMedia({ reducedMotion: "reduce" })
    await installReadFixtures(page, { detailMarkdown: `## Code\n\n\`\`\`ts\n${source}\n\`\`\`` })

    // When: the actual editor output is rendered through the article sanitizer.
    const body = page.getByRole("region", { name: "文章正文" })
    const articleLoaded = page.waitForResponse(response =>
      new URL(response.url()).pathname === "/api/v1/articles/101" && response.request().method() === "GET")
    await page.goto("/articles/101")
    await articleLoaded
    await body.waitFor({ state: "visible" })
    const container = body.locator("details.md-editor-code")
    const code = container.locator("pre code")
    const lines = code.locator(".md-editor-code-block")
    // Highlight loading replaces preview HTML; interact only after that render is complete.
    await code.locator(".hljs-keyword").first().waitFor({ state: "visible" })

    // Then: code uses block layout, retains its lines, and scrolls without widening the page.
    await expect(container).toHaveAttribute("open", "")
    await expect(code).toHaveCSS("display", "block")
    await expect(lines).toHaveCSS("display", "inline-block")
    await expect(lines).toHaveText(source)
    await expect(code.locator("[rn-wrapper] > span")).toHaveCount(6)
    await expect(code.locator("[rn-wrapper]")).toHaveAttribute("aria-hidden", "true")
    const geometry = await lines.evaluate(element => ({
      scrollable: element.scrollWidth > element.clientWidth,
      pageOverflow: document.documentElement.scrollWidth > innerWidth,
    }))
    expect(geometry).toEqual({ scrollable: true, pageOverflow: false })
    await container.scrollIntoViewIfNeeded()
    await page.screenshot({ path: testInfo.outputPath(`code-${theme}.png`), animations: "disabled" })
    await container.locator("summary").click()
    await expect(container).not.toHaveAttribute("open")
    await expect(code).not.toBeVisible()
    await container.locator("summary").click()
    await expect(code).toBeVisible()
  })
}
