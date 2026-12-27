import type { Page } from "@playwright/test"
import { author } from "../session"
import { installReadFixtures } from "../t13/fixtures/api-fixtures"

/** 仅在指定 Page 上装配作者组件；Vite 生产构建不引用此入口。 */
export async function installAuthorFixture(page: Page): Promise<void> {
  await installReadFixtures(page, { session: author })
  await page.route("/author/**", async route => {
    if (!route.request().isNavigationRequest()) return route.fallback()
    // 只替换导航请求的资源，地址栏保留原深链供正式路由解析。
    await route.continue({ url: new URL("/tests/e2e/author/index.html", route.request().url()).href })
  })
}
