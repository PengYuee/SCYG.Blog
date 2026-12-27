import { AxiosError, AxiosHeaders, type AxiosResponse } from "axios"
import { setActivePinia } from "pinia"
import { afterEach, describe, expect, it, vi } from "vitest"
import { configureHttp, HttpRequestError, http, normalizeHttpError } from "@/request/http"
import { configureAuthorAuth } from "@/request/auth-policy"
import { createAuthApi } from "@/request/api/auth"
import { authFixture, blogSession } from "./auth-fixture"

describe("HTTP error characterization", () => {
  afterEach(() => {
    delete http.defaults.baseURL
    setActivePinia(undefined)
    configureAuthorAuth(() => ({ expectedUserId: blogSession().user.id, onUnauthorized: vi.fn() }))
    vi.unstubAllGlobals()
  })
  it("starts without a Vite-origin API fallback", () => {
    // Given / When: 共享客户端尚未读取运行时配置。
    const baseUrl = http.defaults.baseURL

    // Then: 客户端不会静默退回 Vite 同源或 /api。
    expect(baseUrl).toBeUndefined()
  })

  it("resolves v1 business APIs against the backend root", () => {
    // Given: 部署配置指向同源网关的根地址。
    configureHttp({ serverUrl: "https://blog.test" })

    // When: Axios 解析一条 v1 业务接口路径。
    const requestUrl = http.getUri({ url: "/api/v1/articles" })

    // Then: 最终请求地址不会重复拼接 /api，也不使用 Vite 来源。
    expect(requestUrl).toBe("https://blog.test/api/v1/articles")
    expect(requestUrl).not.toContain("localhost:4173")
  })
  it.each([401, 403, 503])("作者写请求使用同源会话和防跨站标记，%i 不重放", async (status) => {
    configureHttp({ serverUrl: "https://blog.test" })
    const { controller, me, logout, notify } = authFixture()
    const author = blogSession(undefined, ["article.create"])
    me.mockResolvedValueOnce(author)
    await controller.restore()
    configureAuthorAuth(controller.captureAuthor)
    const fetcher = vi.fn(async (_request: Request) => new Response("{}", { status }))
    vi.stubGlobal("fetch", fetcher)
    await expect(http.post("/api/v1/manage/articles", {}, {
      authPolicy: "author", headers: { Authorization: "Bearer stale", "X-Expected-User-Id": "stale" },
    })).rejects.toMatchObject({ status })
    expect(fetcher).toHaveBeenCalledOnce()
    const request = fetcher.mock.calls[0]?.[0]
    expect(request).toMatchObject({ credentials: "same-origin", mode: "same-origin", redirect: "error", method: "POST" })
    expect(request?.headers.get("Authorization")).toBeNull()
    expect(request?.headers.get("X-Expected-User-Id")).toBe(author.user.id)
    expect(request?.headers.get("X-CSRF-Protection")).toBe("1")
    expect(me).toHaveBeenCalledTimes(status === 403 ? 2 : 1)
    expect(logout).not.toHaveBeenCalled()
    expect(notify).toHaveBeenCalledTimes(status === 401 ? 2 : 1)
    if (status === 401) expect(controller.currentState().kind).toBe("expired")
    else expect(controller.currentState()).toEqual({ kind: "authenticated", session: status === 403 ? blogSession() : author })
  })
  it.each([200, 503])("退出返回 %i JSON 时继续交付 IAM 退出地址", async (status) => {
    configureHttp({ serverUrl: "https://blog.test" })
    const response = { logoutUrl: "https://iam.test/logout" }
    const fetcher = vi.fn(async (_request: Request) => Response.json(response, { status }))
    vi.stubGlobal("fetch", fetcher)
    await expect(createAuthApi(http).logout()).resolves.toEqual(response)
    expect(fetcher).toHaveBeenCalledOnce()
    const request = fetcher.mock.calls[0]?.[0]
    expect(request).toMatchObject({ url: "https://blog.test/api/v1/auth/logout", method: "POST", credentials: "same-origin" })
    expect(request?.headers.get("X-CSRF-Protection")).toBe("1")
    expect(request?.headers.get("Authorization")).toBeNull()
    expect(request?.headers.get("X-Expected-User-Id")).toBeNull()
  })
  it("退出返回 503 Problem 时保留错误详情，不当作退出成功", async () => {
    configureHttp({ serverUrl: "https://blog.test" })
    const problem = { type: "about:blank", title: "不可用", status: 503, detail: "无法继续退出", instance: "/api/v1/auth/logout", errors: {}, requestId: "logout-1" }
    const fetcher = vi.fn(async () => Response.json(problem, { status: 503, headers: { "Content-Type": "application/problem+json" } }))
    vi.stubGlobal("fetch", fetcher)
    await expect(createAuthApi(http).logout()).rejects.toMatchObject({ status: 503, detail: "无法继续退出", requestId: "logout-1" })
    expect(fetcher).toHaveBeenCalledOnce()
  })
  it("preserves explicitly supplied HttpRequestError fields", () => {
    // Given: a stable code, status and original cause.
    const cause = new TypeError("transport")

    // When: the request error is constructed.
    const error = new HttpRequestError("request failed", 503, "UPSTREAM", cause)

    // Then: callers can inspect every stable field.
    expect(error).toMatchObject({ name: "HttpRequestError", message: "request failed", status: 503, code: "UPSTREAM", cause })
  })

  it("normalizes an Axios response message before transport fallbacks", () => {
    // Given: Axios returned a structured backend error response.
    const response = { status: 422, data: { message: "invalid article" } } satisfies Pick<AxiosResponse, "status" | "data">
    const axiosError = responseError(response)

    // When: the response interceptor normalizes the rejection.
    const error = normalizeHttpError(axiosError)

    // Then: backend message, HTTP status and Axios code remain observable.
    expect(error).toMatchObject({ message: "invalid article", status: 422, code: "ERR_BAD_REQUEST" })
  })

  it("preserves complete RFC 9457 problem details", () => {
    const response = {
      status: 412,
      data: {
        type: "/problems/precondition",
        title: "版本冲突",
        status: 412,
        detail: "文章版本已变化",
        instance: "/api/v1/manage/articles/7",
        requestId: "req-1",
        errors: {},
      }
    } satisfies Pick<AxiosResponse, "status" | "data">
    const axiosError = responseError(response)

    const error = normalizeHttpError(axiosError)

    expect(error).toMatchObject({ message: "文章版本已变化", status: 412, detail: "文章版本已变化", requestId: "req-1" })
    expect(error.errors).toEqual({})
  })
  it("normalizes non-Axios values with the unknown error contract", () => {
    // Given: a rejection outside Axios.
    const cause = new RangeError("unexpected")

    // When: the interceptor boundary receives it.
    const error = normalizeHttpError(cause)

    // Then: it receives the stable unknown fallback.
    expect(error).toMatchObject({ message: "请求发生未知错误", status: undefined, code: "UNKNOWN", cause })
  })
})

function responseError(response: Pick<AxiosResponse, "status" | "data">) {
  const config = { headers: new AxiosHeaders() }
  return new AxiosError("Request failed", "ERR_BAD_REQUEST", config, undefined, {
    ...response, config, headers: new AxiosHeaders(), statusText: "Request failed",
  })
}
