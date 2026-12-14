import { expect, type Locator, type Page } from "@playwright/test"

/** 首页桌面几何快照。 */
type DesktopGeometry = {
  readonly contentTop: number
  readonly bodyTop: number
  readonly headerBottom: number
  readonly viewportWidth: number
  readonly shellWidth: number
  readonly authorRailWidth: number
  readonly filterRailWidth: number
  readonly railColumns: number
  readonly articleColumns: number
  readonly overflow: number
}

/** 验证首页 Hero、内容边界、壳层、三栏、单列文章和溢出契约。 */
export async function expectDesktopGeometry(page: Page): Promise<void> {
  const hero = page.locator(".public-hero")
  await expect(hero).toBeVisible()
  await expect(page.locator("#blog-content")).toBeHidden()
  const heroHeight = await hero.evaluate((element) => element.getBoundingClientRect().height)
  expect(Math.abs(heroHeight - (page.viewportSize()?.height ?? 0))).toBeLessThanOrEqual(1)
  await page.getByTestId("hero-scroll-cue").click()
  await expect(hero).toBeHidden()
  await expect(page.locator("#blog-content")).toBeVisible()
  await expect(page.getByTestId("article-grid")).toBeVisible()
  const geometry = await page.evaluate<DesktopGeometry | null>(() => {
    const header = document.querySelector<HTMLElement>("header[data-state]")
    const content = document.querySelector<HTMLElement>("#blog-content")
    const shell = content?.querySelector<HTMLElement>(".blog-shell")
    const rails = shell?.querySelector<HTMLElement>(".home-content-grid")
    const authorRail = rails?.querySelector<HTMLElement>(".home-author-rail")
    const filterRail = rails?.querySelector<HTMLElement>(".home-filter-rail")
    const articleList = rails?.querySelector<HTMLElement>("[data-testid='article-grid']")
    if (header === null || content === null || shell == null || rails == null || authorRail == null || filterRail == null || articleList == null) return null
    return {
      contentTop: content.getBoundingClientRect().top,
      bodyTop: shell.getBoundingClientRect().top,
      headerBottom: header.getBoundingClientRect().bottom,
      viewportWidth: document.documentElement.clientWidth,
      shellWidth: shell.getBoundingClientRect().width,
      authorRailWidth: authorRail.getBoundingClientRect().width,
      filterRailWidth: filterRail.getBoundingClientRect().width,
      railColumns: getComputedStyle(rails).gridTemplateColumns.split(" ").length,
      articleColumns: getComputedStyle(articleList).gridTemplateColumns.split(" ").length,
      overflow: document.documentElement.scrollWidth - document.documentElement.clientWidth,
    }
  })
  expect(geometry).not.toBeNull()
  expect(geometry?.contentTop).toBe(0)
  expect(geometry?.bodyTop).toBeGreaterThanOrEqual(geometry?.headerBottom ?? Number.POSITIVE_INFINITY)
  expect(await page.evaluate(() => window.scrollY)).toBe(0)
  expect(geometry?.shellWidth).toBe(Math.min(1500, (geometry?.viewportWidth ?? 0) - 2 * 24))
  expect(geometry?.authorRailWidth).toBe(220)
  expect(geometry?.filterRailWidth).toBe(280)
  expect(geometry?.railColumns).toBe(3)
  expect(geometry?.articleColumns).toBe(1)
  expect(geometry?.overflow).toBe(0)
}

/** 检测关键中文文本的实际裁切，同时允许标题自然多行展开。 */
export async function expectCjkUnclipped(locator: Locator): Promise<void> {
  const measurements = await locator.evaluateAll((elements) => elements.map((element) => {
    if (!(element instanceof HTMLElement)) return { tag: "UNKNOWN", overflowX: "", overflowY: "", lineClamp: "", visible: false, widthFits: false, strictHeightFits: false, verticalSafe: false, insideViewport: false, singleLineControl: false }
    const rectangle = element.getBoundingClientRect()
    const style = getComputedStyle(element)
    const tag = element.tagName
    const singleLineControl = tag === "BUTTON" || tag === "INPUT" || tag === "SELECT"
    const strictHeightFits = element.scrollHeight <= element.clientHeight + 1
    const clipsVerticalOverflow = style.overflowY === "hidden" || style.overflowY === "clip"
    const lineClamp = style.webkitLineClamp
    const hasLineClamp = lineClamp !== "none" && lineClamp !== "" && lineClamp !== "0"
    return {
      tag,
      overflowX: style.overflowX,
      overflowY: style.overflowY,
      lineClamp,
      visible: element.clientWidth > 0 && element.clientHeight > 0,
      widthFits: element.scrollWidth <= element.clientWidth + 1,
      strictHeightFits,
      // 自然多行标题可高于单行内容盒；只有隐藏溢出或 line-clamp 时才要求严格高度拟合。
      verticalSafe: strictHeightFits || (!singleLineControl && !clipsVerticalOverflow && !hasLineClamp),
      insideViewport: rectangle.left >= -1 && rectangle.right <= document.documentElement.clientWidth + 1,
      singleLineControl,
    }
  }))
  expect(measurements.length).toBeGreaterThan(0)
  for (const measurement of measurements) {
    expect(measurement.visible, `${measurement.tag} 应具有非零可见内容盒`).toBe(true)
    expect(measurement.widthFits, `${measurement.tag} 不应发生水平裁切`).toBe(true)
    expect(measurement.insideViewport, `${measurement.tag} 必须保持在视口内`).toBe(true)
    expect(measurement.verticalSafe, `${measurement.tag} 不应被 overflow 或 line-clamp 垂直截断`).toBe(true)
    if (measurement.singleLineControl) expect(measurement.strictHeightFits, `${measurement.tag} 单行控件必须完整容纳内容`).toBe(true)
  }
}
