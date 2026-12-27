import axios from "axios"
import type { RuntimeConfig } from "@/config/runtime"
import { HttpRequestError, parseProblemDetails, parseRetryAfter } from "@/request/http-error"
import { EXPECTED_USER_HEADER, requestIdentity, type AccessFailure, type RequestAuth } from "@/request/auth-policy"
export { HttpRequestError } from "@/request/http-error"

declare module "axios" {
  interface AxiosRequestConfig { authPolicy?: RequestAuth; onUnauthorized?: AccessFailure | undefined }
}
// XHR 的 withCredentials=false 仍会发送同源 Cookie；fetch 才能为匿名请求显式省略。
export const http = axios.create({
  adapter: "fetch",
  fetchOptions: { mode: "same-origin", redirect: "error" },
  timeout: 10_000,
  headers: { Accept: "application/json, application/problem+json" },
})
export function configureHttp(config: RuntimeConfig): void { http.defaults.baseURL = config.serverUrl }
export function normalizeHttpError(error: unknown): HttpRequestError {
  if (!axios.isAxiosError(error)) return new HttpRequestError("请求发生未知错误", undefined, "UNKNOWN", error)
  const data: unknown = error.response?.data
  const problem = parseProblemDetails(data)
  const responseMessage = typeof data === "object" && data !== null && "message" in data && typeof data.message === "string" && data.message.trim() !== "" ? data.message : undefined
  return new HttpRequestError(problem?.detail ?? responseMessage ?? "网络请求失败，请检查状态后重试", error.response?.status ?? problem?.status, problem?.code ?? error.code ?? "HTTP_ERROR", error, problem, parseRetryAfter(error.response?.headers?.["retry-after"]))
}
http.interceptors.request.use((config) => {
  const identity = requestIdentity(config.authPolicy ?? "none")
  config.onUnauthorized = identity.onUnauthorized
  if (identity.expectedUserId === undefined) config.headers.delete(EXPECTED_USER_HEADER)
  else config.headers.set(EXPECTED_USER_HEADER, identity.expectedUserId)
  if (config.authPolicy === "author") config.fetchOptions = { ...config.fetchOptions, cache: "no-store" }
  if (identity.credentials === "omit") config.withCredentials = false
  else delete config.withCredentials // fetch 默认使用 same-origin
  if (identity.bearer === undefined) config.headers.delete("Authorization")
  else config.headers.set("Authorization", `Bearer ${identity.bearer}`)
  if (identity.credentials === "same-origin" && !["get", "head", "options"].includes(config.method ?? "get")) {
    config.headers.set("X-CSRF-Protection", "1")
  }
  return config
}, (error: unknown) => { throw error }, { synchronous: true })
http.interceptors.response.use((response) => response, (error: unknown) => {
  if (axios.isAxiosError(error)) {
    const status = error.response?.status
    if (status === 401 || status === 403) error.config?.onUnauthorized?.(status)
  }
  return Promise.reject(normalizeHttpError(error))
})
