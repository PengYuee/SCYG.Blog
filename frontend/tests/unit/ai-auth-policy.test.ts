import { AxiosError, AxiosHeaders } from "axios"
import { afterEach, describe, expect, it, vi } from "vitest"
import { setActivePinia } from "pinia"
import { http, normalizeHttpError } from "@/request/http"
import { configureAnonymousAuth, configureAuthorAuth } from "@/request/auth-policy"
import { clearAuthorAiState } from "@/services/ai-session-state"
import { authFixture, blogSession } from "./auth-fixture"
import type { Problem } from "@/request/generated"

afterEach(() => {
  configureAuthorAuth(() => ({ expectedUserId: blogSession().user.id, onUnauthorized: vi.fn() }))
  configureAnonymousAuth(() => undefined, () => undefined)
  clearAuthorAiState()
  setActivePinia(undefined)
})
describe("explicit HTTP auth domains", () => {
  it("anonymous 401 invalidates only anonymous and none sends no Bearer", async () => {
    const authorExpired = vi.fn()
    const anonymousExpired = vi.fn()
    configureAuthorAuth(() => ({ expectedUserId: blogSession().user.id, onUnauthorized: authorExpired }))
    configureAnonymousAuth(() => "anonymous", anonymousExpired)
    await expect(http.get("/api/v1/runs/run", { authPolicy: "anonymous", adapter: async (config) => {
      expect(config.headers.get("Authorization")).toBe("Bearer anonymous")
      expect(config.headers.get("X-Expected-User-Id")).toBeUndefined()
      expect(config.withCredentials).toBe(false)
      throw new AxiosError("unauthorized", "ERR_BAD_REQUEST", config, undefined, { config, status: 401, statusText: "Unauthorized", data: {}, headers: new AxiosHeaders() })
    } })).rejects.toMatchObject({ status: 401 })
    expect(anonymousExpired).toHaveBeenCalledOnce()
    expect(authorExpired).not.toHaveBeenCalled()
    await http.post("/api/v1/public/ai/session", undefined, { authPolicy: "none", headers: { Authorization: "Bearer stale" }, adapter: async (config) => {
      expect(config.headers.get("Authorization")).toBeUndefined()
      expect(config.headers.get("X-CSRF-Protection")).toBeUndefined()
      expect(config.withCredentials).toBe(false)
      return { config, status: 200, statusText: "OK", data: {}, headers: new AxiosHeaders() }
    } })
  })
  it("旧作者请求迟到的 401 不会让新账号过期", async () => {
    const { controller, me, notify } = authFixture()
    await controller.restore()
    configureAuthorAuth(controller.captureAuthor)
    const current = blogSession("b".repeat(32))
    await expect(http.get("/api/v1/manage/articles", { authPolicy: "author", adapter: async (config) => {
      expect(config.headers.get("X-Expected-User-Id")).toBe(blogSession().user.id)
      me.mockResolvedValueOnce(current)
      await controller.restore("passive")
      throw new AxiosError("unauthorized", "ERR_BAD_REQUEST", config, undefined, { config, status: 401, statusText: "Unauthorized", data: {}, headers: new AxiosHeaders() })
    } })).rejects.toMatchObject({ status: 401 })
    expect(controller.currentState()).toEqual({ kind: "authenticated", session: current })
    expect(notify).toHaveBeenCalledOnce()
  })
  it("匿名凭据轮换后旧请求的 401 不会清理新凭据", async () => {
    let token = "old"
    const expired = vi.fn()
    configureAnonymousAuth(() => token, expired)
    await expect(http.get("/api/v1/runs/run", { authPolicy: "anonymous", adapter: async (config) => {
      expect(config.headers.get("Authorization")).toBe("Bearer old")
      token = "new"
      throw new AxiosError("unauthorized", "ERR_BAD_REQUEST", config, undefined, { config, status: 401, statusText: "Unauthorized", data: {}, headers: new AxiosHeaders() })
    } })).rejects.toMatchObject({ status: 401 })
    expect(expired).not.toHaveBeenCalled()
  })
  it("匿名凭据缺失时拒绝发送，不回退到本站会话", async () => {
    const adapter = vi.fn()
    const capture = vi.fn(() => ({ expectedUserId: blogSession().user.id, onUnauthorized: vi.fn() }))
    configureAuthorAuth(capture)
    configureAnonymousAuth(() => undefined, vi.fn())
    await expect(http.get("/api/v1/runs/run", { authPolicy: "anonymous", adapter })).rejects.toMatchObject({ code: "ANONYMOUS_SESSION_EXPIRED" })
    expect(adapter).not.toHaveBeenCalled()
    expect(capture).not.toHaveBeenCalled()
  })
  it("Axios normalizes Retry-After and publicly coded Problem", () => {
    const problem = { type: "about:blank", title: "繁忙", status: 429, detail: "等待后手动重试", instance: "/api/v1/public/ai/search", errors: {}, code: "rate_limited", requestId: "public-request" } satisfies Problem
    const error = new AxiosError("busy", "ERR_BAD_RESPONSE", undefined, undefined, { config: { headers: new AxiosHeaders() }, status: 429, statusText: "Busy", headers: new AxiosHeaders({ "retry-after": "0" }), data: problem })
    expect(normalizeHttpError(error)).toMatchObject({ status: 429, retryAfterSeconds: 0, code: "rate_limited", detail: "等待后手动重试", requestId: "public-request" })
  })
})
