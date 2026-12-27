import { expect, type Page, type Request, type Route } from "@playwright/test"
import type { AuthSession, LogoutResponse, Problem } from "../../src/request/generated"
import { blogOrigin } from "./https"

export const reader: AuthSession = {
  user: { id: "0123456789abcdef0123456789abcdef", nickname: "测试读者", avatarUrl: "" },
  allPermissions: false,
  permissions: [],
  settingsUrl: "https://iam.example.test/settings",
}
export const author: AuthSession = {
  ...reader,
  user: { id: "fedcba9876543210fedcba9876543210", nickname: "测试作者", avatarUrl: "" },
  allPermissions: true,
}
export const mePath = "/api/v1/auth/me"
export const logoutPath = "/api/v1/auth/logout"
export const iamLogout = "https://iam.example.test/logout"
export const unauthorized = /^Failed to load resource: the server responded with a status of 401 \(Unauthorized\)$/
const selector = "__Host-blog-session"
const generation = `${selector}-e2e`

export async function setSessionCookies(page: Page): Promise<void> {
  await page.context().addCookies([
    { name: selector, value: "e2e" },
    { name: generation, value: "fixture-session" },
  ].map(cookie => ({ ...cookie, url: `${blogOrigin}/`, secure: true, httpOnly: true, sameSite: "Lax" as const })))
}

export async function expectSessionRequest(request: Request): Promise<void> {
  expect(new URL(request.url()).origin).toBe(blogOrigin)
  const cookies = (await request.headerValue("cookie"))?.split("; ")
  expect(cookies).toEqual(expect.arrayContaining([`${selector}=e2e`, `${generation}=fixture-session`]))
  expect(await request.headerValue("authorization")).toBeNull()
  if (request.method() !== "GET") {
    expect(await request.headerValue("origin")).toBe(blogOrigin)
    expect(await request.headerValue("x-csrf-protection")).toBe("1")
  }
}

export async function rejectSession(route: Route, status: 401 | 403 | 503): Promise<void> {
  const problem = {
    type: "about:blank", title: "会话请求被拒绝", status, detail: "无法确认会话",
    instance: new URL(route.request().url()).pathname, requestId: "e2e-auth-request", errors: {},
  } satisfies Problem
  await route.fulfill({ status, contentType: "application/problem+json", json: problem })
}

/** 无会话的用例显式传 null；退出后保留选择器也不能再恢复用户。 */
export async function installSession(page: Page, session: AuthSession | null = reader, afterLogin = reader): Promise<void> {
  if (session) await setSessionCookies(page)
  await page.route(mePath, async route => {
    const request = route.request()
    expect(request.method()).toBe("GET")
    expect(await request.headerValue("authorization")).toBeNull()
    if (!(await request.headerValue("cookie"))?.includes(`${generation}=`)) return rejectSession(route, 401)
    await expectSessionRequest(request)
    await route.fulfill({ json: session ?? afterLogin })
  })
}

export async function installLogout(page: Page, status: 200 | 503 = 200): Promise<void> {
  await page.route(logoutPath, async route => {
    expect(route.request().method()).toBe("POST")
    await expectSessionRequest(route.request())
    await route.fulfill({
      status,
      headers: { "Set-Cookie": `${generation}=; Path=/; Secure; HttpOnly; SameSite=Lax; Max-Age=0` },
      json: { logoutUrl: iamLogout } satisfies LogoutResponse,
    })
  })
  await page.route(iamLogout, async route => {
    expect(route.request().isNavigationRequest()).toBe(true)
    expect(await route.request().headerValue("cookie")).toBeNull()
    await route.fulfill({ contentType: "text/html; charset=utf-8", body: `<link rel="icon" href="data:,"><a href="${blogOrigin}/">返回博客</a>` })
  })
}
