import { setActivePinia } from "pinia"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { SseParser, streamSse, type SseFrame } from "@/request/sse"
import { configureAnonymousAuth, configureAuthorAuth } from "@/request/auth-policy"
import { parseRetryAfter, HttpRequestError } from "@/request/http-error"
import type { Problem } from "@/request/generated"
import { clearAuthorAiState } from "@/services/ai-session-state"
import { authFixture, blogSession } from "./auth-fixture"

beforeEach(() => {
  configureAuthorAuth(() => ({ expectedUserId: blogSession().user.id, onUnauthorized: vi.fn() }))
  configureAnonymousAuth(() => "anonymous-token", () => undefined)
})
afterEach(() => {
  configureAuthorAuth(() => ({ expectedUserId: blogSession().user.id, onUnauthorized: vi.fn() }))
  configureAnonymousAuth(() => undefined, () => undefined)
  clearAuthorAiState()
  setActivePinia(undefined)
})
describe("AI streaming boundary", () => {
  it("confirms a valid idle subscription without emitting heartbeat events", async () => {
    const ready = vi.fn()
    const emit = vi.fn()
    const subscribe = (type: string) => streamSse("https://blog.test", "/api/v1/runs/run-safe/events", "author", new AbortController().signal, undefined, emit,
      async () => new Response(": heartbeat\n\n", { headers: { "Content-Type": type } }), ready)
    await expect(subscribe("application/json")).rejects.toMatchObject({ code: "INVALID_STREAM" })
    expect(ready).not.toHaveBeenCalled()
    await subscribe("text/event-stream")
    expect(ready).toHaveBeenCalledOnce()
    expect(emit).not.toHaveBeenCalled()
  })
  it("handles CR split across chunks, multiline data and discards unfinished frames", () => {
    const frames: SseFrame[] = []
    const parser = new SseParser((frame) => frames.push(frame))
    parser.push(": heartbeat\r")
    parser.push("\nid: opaque:9\r\ndata: first\r")
    parser.push("\ndata: second\r\n\r")
    parser.push("\ndata: unfinished")
    expect(frames).toEqual([{ data: "first\nsecond", event: "message", cursor: "opaque:9" }])
  })
  it("decodes UTF8 across byte chunks and sends runtime-origin Bearer and opaque cursor", async () => {
    const bytes = new TextEncoder().encode("id: not-a-number\ndata: 中文\n\n")
    const frames: SseFrame[] = []
    const fetcher = vi.fn(async () => new Response(new ReadableStream({ start(controller) { for (const byte of bytes) controller.enqueue(new Uint8Array([byte])); controller.close() } }), { headers: { "Content-Type": "text/event-stream" } }))
    await streamSse("https://blog.test", "/api/v1/runs/run-safe/events", "anonymous", new AbortController().signal, "opaque/old", (frame) => frames.push(frame), fetcher)
    expect(frames[0]?.data).toBe("中文")
    expect(fetcher).toHaveBeenCalledWith("https://blog.test/api/v1/runs/run-safe/events", expect.objectContaining({ credentials: "omit", headers: { Accept: "text/event-stream", Authorization: "Bearer anonymous-token", "Last-Event-ID": "opaque/old" } }))
  })
  it("preserves the configured Blog deployment path for event subscriptions", async () => {
    const fetcher = vi.fn<typeof fetch>(async () => new Response("data: complete\n\n", { headers: { "Content-Type": "text/event-stream" } }))
    await streamSse("https://blog.test/deployment", "/api/v1/runs/run-safe/events", "anonymous", new AbortController().signal, undefined, () => undefined, fetcher)
    expect(fetcher.mock.calls[0]?.[0]).toBe("https://blog.test/deployment/api/v1/runs/run-safe/events")
  })
  it("never sends credentials to a different stream origin", async () => {
    const fetcher = vi.fn()
    await expect(streamSse("https://blog.test", "https://other.test/api/v1/runs/run-safe/events", "author", new AbortController().signal, undefined, () => undefined, fetcher)).rejects.toMatchObject({ code: "INVALID_STREAM_URL" })
    expect(fetcher).not.toHaveBeenCalled()
  })
  it("normalizes SSE 429 Retry-After including zero without invalidating author", async () => {
    const authorInvalidated = vi.fn()
    configureAuthorAuth(() => ({ expectedUserId: blogSession().user.id, onUnauthorized: authorInvalidated }))
    const problem = { type: "about:blank", title: "Busy", status: 429, detail: "请稍后重试", instance: "/api/v1/runs/run-safe/events", errors: {}, code: "rate_limited", requestId: "r1" } satisfies Problem
    const fetcher = vi.fn(async () => new Response(JSON.stringify(problem), { status: 429, headers: { "Retry-After": "0" } }))
    await expect(streamSse("https://blog.test", "/api/v1/runs/run-safe/events", "anonymous", new AbortController().signal, undefined, () => undefined, fetcher)).rejects.toMatchObject({ status: 429, retryAfterSeconds: 0, requestId: "r1" })
    expect(authorInvalidated).not.toHaveBeenCalled()
  })
  it.each([undefined, null, "", "-1", "1.2", "tomorrow", "9007199254740992", " 2 "])("ignores invalid Retry-After %s", (value) => { expect(parseRetryAfter(value)).toBeUndefined() })
  it("preserves valid waiting seconds", () => { expect(parseRetryAfter("0")).toBe(0); expect(parseRetryAfter("12")).toBe(12) })
  it.each([401, 403])("作者重连携带预期用户、同源会话和游标，%i 不重试或切换为匿名", async (status) => {
    const { controller, me } = authFixture()
    const author = blogSession(undefined, ["article.read", "ai.use"])
    me.mockResolvedValue(author)
    await controller.restore()
    const anonymous = vi.fn()
    configureAuthorAuth(controller.captureAuthor)
    configureAnonymousAuth(() => "anonymous-token", anonymous)
    const fetcher = vi.fn(async () => new Response("{}", { status }))
    await expect(streamSse("https://blog.test", "/api/v1/runs/run-safe/events", "author", new AbortController().signal, "cursor:9", vi.fn(), fetcher))
      .rejects.toMatchObject({ status })
    expect(fetcher).toHaveBeenCalledOnce()
    expect(fetcher).toHaveBeenCalledWith("https://blog.test/api/v1/runs/run-safe/events", expect.objectContaining({
      credentials: "same-origin", mode: "same-origin", redirect: "error",
      headers: { Accept: "text/event-stream", "Last-Event-ID": "cursor:9", "X-Expected-User-Id": author.user.id },
    }))
    expect(me).toHaveBeenCalledTimes(status === 403 ? 2 : 1)
    expect(controller.currentState().kind).toBe(status === 401 ? "expired" : "authenticated")
    expect(anonymous).not.toHaveBeenCalled()
  })
  it("a late unauthorized stream cannot expire a newer session", async () => {
    const { controller, me, notify } = authFixture()
    me.mockResolvedValueOnce(blogSession(undefined, ["article.read", "ai.use"]))
    await controller.restore()
    configureAuthorAuth(controller.captureAuthor)
    const current = blogSession("b".repeat(32))
    const pending = Promise.withResolvers<Response>()
    const fetcher = vi.fn(() => pending.promise)
    const request = streamSse("https://blog.test", "/api/v1/runs/run-safe/events", "author", new AbortController().signal, undefined, () => undefined, fetcher)
    me.mockResolvedValueOnce(current)
    await controller.restore("passive")
    pending.resolve(new Response("{}", { status: 401 }))
    await expect(request).rejects.toBeInstanceOf(HttpRequestError)
    expect(controller.currentState()).toEqual({ kind: "authenticated", session: current })
    expect(notify).toHaveBeenCalledOnce()
  })
})
