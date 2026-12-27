import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { setActivePinia } from "pinia"
import type { AgentRun } from "@/request/generated"
import { createAiApi, type AiApi } from "@/request/api/ai"
import { configureAuthorAuth, SessionSuspendedError } from "@/request/auth-policy"
import { configureHttp, http } from "@/request/http"
import { createAiRun, type AiRunController } from "@/services/ai-run"
import { clearAuthorAiState } from "@/services/ai-session-state"
import { HttpRequestError } from "@/request/http-error"
import { ApiParseError } from "@/types/api"
import { authFixture, blogSession } from "./auth-fixture"
const run: AgentRun = { runId: "run-safe", status: "running", capability: "write", recipeId: "writing-v1", recipeVersion: "v1", createdAt: "2026-10-10T00:00:00Z", updatedAt: "2026-10-10T00:00:00Z", streamUrl: "/api/v1/runs/run-safe/events", pendingInteraction: null, failure: null, result: null }
let controller: AiRunController | undefined
const storage = new Map<string, string>()
function api(): AiApi {
  return { session: vi.fn(), create: vi.fn(), get: vi.fn(async () => run), resume: vi.fn(), cancel: vi.fn(), events: vi.fn(async (_run, _auth, signal) => { await new Promise<void>((resolve) => signal.addEventListener("abort", () => resolve(), { once: true })) }) }
}
beforeEach(() => {
  storage.clear()
  vi.useFakeTimers()
  vi.stubGlobal("window", { setInterval })
  vi.stubGlobal("sessionStorage", { getItem: (key: string) => storage.get(key) ?? null, setItem: (key: string, value: string) => storage.set(key, value) })
})
afterEach(() => { controller?.stop(); controller = undefined; vi.useRealTimers(); vi.unstubAllGlobals() })
describe("AI authoritative lifecycle", () => {
  it("复核暂停后同人只续读，真实 403 停止读取，两者均不重放未确认的取消", async () => {
    const { controller: auth, me } = authFixture()
    me.mockResolvedValue(blogSession(undefined, ["article.read", "ai.use"]))
    await auth.restore()
    configureAuthorAuth(auth.captureAuthor)
    const serverUrl = "https://blog.test"
    configureHttp({ serverUrl })
    const fetcher = vi.fn(async (_request: Request) => Response.json(run))
    vi.stubGlobal("fetch", fetcher)
    try {
      const service = createAiApi(http, serverUrl)
      const initial = Promise.withResolvers<Parameters<AiApi["events"]>>()
      const reconnected = Promise.withResolvers<Parameters<AiApi["events"]>>()
      const subscriptions = [initial, reconnected]
      const events = vi.fn<AiApi["events"]>(async (...args) => {
        const [, , signal] = args
        subscriptions.shift()?.resolve(args)
        await new Promise<void>(resolve => signal.addEventListener("abort", () => resolve(), { once: true }))
      })
      service.events = events
      storage.set("test", JSON.stringify({ pending: { kind: "cancel", key: crypto.randomUUID(), createdAt: Date.now() } }))
      controller = createAiRun(service, "author", run.runId, "test")
      const first = controller.connect()
      const [, identity, signal, , emit] = await initial.promise
      expect(identity).toBe("author")
      const pending = Promise.withResolvers<ReturnType<typeof blogSession>>()
      me.mockReturnValueOnce(pending.promise)
      const checking = auth.restore("passive")
      emit({ event: "message", cursor: "opaque:9", data: JSON.stringify({ event_id: "changed", run_id: run.runId }) })
      await first
      expect(signal.aborted).toBe(true)
      expect(controller.state.error).toBeInstanceOf(SessionSuspendedError)
      expect(controller.state.run).toEqual(run)
      expect(fetcher).toHaveBeenCalledOnce()

      pending.resolve(blogSession(undefined, ["article.read", "ai.use"]))
      await checking
      const resumed = controller.connect()
      const [, resumedIdentity, resumedSignal, cursor] = await reconnected.promise
      expect(resumedIdentity).toBe("author")
      expect(cursor).toBe("opaque:9")
      expect(controller.state.error).toBeNull()
      expect(controller.state.pendingOperation).toBe("cancel")
      expect(fetcher.mock.calls.map(([request]) => [request.method, request.url, request.credentials])).toEqual([
        ["GET", "https://blog.test/api/v1/runs/run-safe", "same-origin"],
        ["GET", "https://blog.test/api/v1/runs/run-safe", "same-origin"],
      ])
      fetcher.mockResolvedValueOnce(new Response("{}", { status: 403 }))
      await expect(controller.refresh()).rejects.toMatchObject({ status: 403 })
      await resumed
      expect(resumedSignal.aborted).toBe(true)
      expect(controller.state).toMatchObject({ run: null, pendingOperation: null, error: { status: 403 } })
      expect(auth.currentState().kind).toBe("authenticated")
      await controller.connect()
      await controller.retryPending()
      expect(fetcher).toHaveBeenCalledTimes(3)
      expect(events).toHaveBeenCalledTimes(2)
    } finally {
      delete http.defaults.baseURL
      configureAuthorAuth(() => ({ expectedUserId: blogSession().user.id, onUnauthorized: vi.fn() }))
      clearAuthorAiState()
      setActivePinia(undefined)
    }
  })
  it("deep link reads before subscribing; leaving never sends cancel", async () => {
    const service = api()
    controller = createAiRun(service, "author", run.runId, "test")
    const connection = controller.connect()
    await vi.advanceTimersByTimeAsync(0)
    expect(service.get).toHaveBeenCalledOnce()
    expect(service.events).toHaveBeenCalledOnce()
    controller.stop()
    await connection
    expect(service.cancel).not.toHaveBeenCalled()
  })
  it("EOF queries snapshot and does not invent success", async () => {
    const service = api()
    vi.mocked(service.events).mockResolvedValue(undefined)
    vi.mocked(service.get).mockResolvedValueOnce(run).mockResolvedValueOnce({ ...run, status: "failed", failure: { code: "model_error", message: "生成失败" }, result: { title: "partial" } })
    controller = createAiRun(service, "author", run.runId, "test")
    await controller.connect()
    expect(controller.state.run).toMatchObject({ status: "failed", result: { title: "partial" }, failure: { code: "model_error" } })
    expect(service.events).toHaveBeenCalledOnce()
  })
  it("503 recovery respects header and is bounded to three retries", async () => {
    const service = api()
    vi.mocked(service.events).mockRejectedValue(new HttpRequestError("busy", 503, "busy", undefined, undefined, 7))
    controller = createAiRun(service, "author", run.runId, "test")
    const connection = controller.connect()
    await vi.advanceTimersByTimeAsync(0)
    expect(service.events).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(6999)
    expect(service.events).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(14001)
    await connection
    expect(service.events).toHaveBeenCalledTimes(4)
    await controller.refresh()
    expect(controller.state.connection).toContain("手动重连")
    expect(controller.state.error).toMatchObject({ status: 503 })
  })
  it("manual terminal snapshot clears the offline error after automatic recovery stops", async () => {
    const service = api()
    const offline = new HttpRequestError("offline", undefined, "ERR_NETWORK", undefined)
    const outage = new TypeError("offline")
    vi.mocked(service.events).mockRejectedValue(outage)
    vi.mocked(service.get).mockResolvedValueOnce(run).mockRejectedValue(offline)
    controller = createAiRun(service, "author", run.runId, "test")
    const connection = controller.connect()
    await vi.advanceTimersByTimeAsync(7000)
    await connection
    expect(controller.state.connection).toContain("手动重连")
    expect(controller.state.error).toBe(offline)

    vi.mocked(service.get).mockResolvedValueOnce(run)
    await controller.refresh()
    expect(controller.state.connection).toContain("手动重连")
    expect(controller.state.error).toBe(outage)

    vi.mocked(service.get).mockResolvedValueOnce({ ...run, status: "succeeded" })
    await controller.refresh()
    expect(controller.state).toMatchObject({ run: { status: "succeeded" }, connection: "任务已结束", error: null })
    expect(service.events).toHaveBeenCalledOnce()
  })
  it("a successful manual query clears earlier failed reads while still waiting for approval", async () => {
    const service = api()
    controller = createAiRun(service, "author", run.runId, "test")
    const connection = controller.connect()
    await vi.advanceTimersByTimeAsync(0)
    vi.mocked(service.events).mock.calls[0]?.[5]?.()
    for (const status of [503, undefined]) {
      const error = new HttpRequestError("offline", status, status ? "BUSY" : "ERR_NETWORK", undefined)
      vi.mocked(service.get).mockRejectedValueOnce(error)
      await expect(controller.refresh()).rejects.toBe(error)
      expect(controller.state.error).toBe(error)
    }
    vi.mocked(service.get).mockResolvedValueOnce({ ...run, status: "waitingForApproval", pendingInteraction: { interactionId: "stage", type: "confirmation", payload: null } })
    await controller.refresh()
    expect(controller.state).toMatchObject({ run: { status: "waitingForApproval" }, connection: "已连接", error: null })
    expect(service.events).toHaveBeenCalledOnce()
    controller.stop()
    await connection
  })
  it("an automatic retry keeps public recovery available until the idle stream is ready", async () => {
    const service = api()
    const outage = new HttpRequestError("busy", 503, "BUSY", undefined)
    vi.mocked(service.events).mockRejectedValueOnce(outage)
    controller = createAiRun(service, "anonymous", run.runId, "test")
    const connection = controller.connect()
    await vi.advanceTimersByTimeAsync(0)
    expect(controller.state.error).toBe(outage)
    await vi.advanceTimersByTimeAsync(1000)
    expect(service.events).toHaveBeenCalledTimes(2)
    expect(controller.state.error).toBe(outage)
    vi.mocked(service.events).mock.calls[1]?.[5]?.()
    expect(controller.state).toMatchObject({ connection: "已连接", error: null, activities: [] })
    vi.mocked(service.events).mock.calls[1]?.[4]({ event: "message", data: JSON.stringify({ event_id: "ready", run_id: run.runId }) })
    expect(controller.state).toMatchObject({ connection: "已连接", error: null })
    controller.stop()
    await connection
  })
  it("manual GET clears a read-only outage without inventing a subscription", async () => {
    const service = api()
    vi.mocked(service.get).mockRejectedValue(new HttpRequestError("offline", undefined, "ERR_NETWORK", undefined))
    controller = createAiRun(service, "author", run.runId, "test")
    const connection = controller.connect()
    await vi.advanceTimersByTimeAsync(7000)
    await connection
    vi.mocked(service.get).mockResolvedValueOnce(run)
    await controller.refresh()
    expect(controller.state.error).toBeNull()
    expect(controller.state.connection).toContain("手动重连")
    expect(service.events).not.toHaveBeenCalled()
  })
  it("a malformed snapshot is not retried as a network outage", async () => {
    const service = api()
    const malformed = new ApiParseError("AI Run", null)
    vi.mocked(service.get).mockRejectedValue(malformed)
    controller = createAiRun(service, "author", run.runId, "test")
    const connection = controller.connect()
    await vi.advanceTimersByTimeAsync(8000)
    await connection
    expect(service.get).toHaveBeenCalledOnce()
    expect(controller.state.error).toBe(malformed)
  })
  it("a recovered GET restores a cursor conflict even after a failed recovery read", async () => {
    const service = api()
    const conflict = new HttpRequestError("cursor", 409, "CONFLICT", undefined)
    vi.mocked(service.events).mockRejectedValueOnce(conflict)
    vi.mocked(service.get).mockResolvedValueOnce(run).mockRejectedValueOnce(new HttpRequestError("failure", 500, "FAILED", undefined))
    controller = createAiRun(service, "author", run.runId, "test")
    await controller.connect()
    expect(controller.state.error).toMatchObject({ status: 500 })
    expect(controller.state.connection).toContain("游标")
    await controller.refresh()
    expect(controller.state.error).toBe(conflict)
  })
  it("a rejected decision takes priority over an earlier stream outage", async () => {
    const service = api()
    const conflict = new HttpRequestError("already answered", 409, "CONFLICT", undefined)
    vi.mocked(service.events).mockRejectedValue(new TypeError("offline"))
    vi.mocked(service.resume).mockRejectedValueOnce(conflict)
    controller = createAiRun(service, "author", run.runId, "test")
    const connection = controller.connect()
    await vi.advanceTimersByTimeAsync(7000)
    await connection
    await controller.mutate("resume", { interactionId: "old", decision: "approve" })
    expect(controller.state.error).toBe(conflict)
    expect(controller.state.pendingOperation).toBeNull()
  })
  it("reconnecting does not resolve an uncertain write", async () => {
    const service = api()
    const failure = new HttpRequestError("failed", 500, "FAILED", undefined)
    vi.mocked(service.cancel).mockRejectedValueOnce(failure)
    controller = createAiRun(service, "author", run.runId, "test")
    await controller.mutate("cancel")
    const connection = controller.connect()
    await vi.advanceTimersByTimeAsync(0)
    vi.mocked(service.events).mock.calls[0]?.[5]?.()
    expect(controller.state.error).toBe(failure)
    expect(controller.state.pendingOperation).toBe("cancel")
    controller.stop()
    await connection
  })
  it("resolving a timed-out Resume does not restore its interrupted subscription", async () => {
    const service = api()
    vi.mocked(service.get).mockResolvedValueOnce({ ...run, status: "waitingForApproval", pendingInteraction: { interactionId: "old", type: "confirmation", payload: null } })
    vi.mocked(service.resume).mockRejectedValueOnce(new HttpRequestError("timeout", undefined, "ETIMEDOUT", undefined))
    controller = createAiRun(service, "author", run.runId, "test")
    const connection = controller.connect()
    await vi.advanceTimersByTimeAsync(0)
    const ready = vi.mocked(service.events).mock.calls[0]?.[5]
    ready?.()
    expect(controller.state.connection).toBe("已连接")
    await controller.mutate("resume", { interactionId: "old", decision: "approve" })
    await connection
    await controller.refresh()
    ready?.()
    expect(controller.state).toMatchObject({ pendingOperation: null, error: null })
    expect(controller.state.connection).toContain("手动重连")
  })
  it("快照被拒后，迟到的断流不再触发补查或覆盖拒绝", async () => {
    const service = api()
    const forbidden = new HttpRequestError("forbidden", 403, "FORBIDDEN", undefined)
    const stream = Promise.withResolvers<void>()
    vi.mocked(service.events).mockReturnValueOnce(stream.promise)
    vi.mocked(service.get).mockResolvedValueOnce(run).mockRejectedValueOnce(forbidden).mockResolvedValueOnce({ ...run, status: "succeeded" })
    controller = createAiRun(service, "author", run.runId, "test")
    const connection = controller.connect()
    await vi.advanceTimersByTimeAsync(0)
    vi.mocked(service.events).mock.calls[0]?.[4]({ event: "message", data: JSON.stringify({ event_id: "changed", run_id: run.runId }) })
    await vi.advanceTimersByTimeAsync(0)
    expect(controller.state.error).toBe(forbidden)
    stream.reject(new TypeError("offline"))
    await connection
    expect(controller.state.connection).toBe("任务不可访问，连接已停止")
    expect(controller.state.run).toBeNull()
    expect(service.get).toHaveBeenCalledTimes(2)
    expect(controller.state.error).toBe(forbidden)
  })
  it("a statusless local configuration error is not a temporary network error", async () => {
    const service = api()
    const invalid = new HttpRequestError("invalid", undefined, "ERR_BAD_OPTION_VALUE", undefined)
    vi.mocked(service.get).mockRejectedValueOnce(invalid).mockResolvedValueOnce({ ...run, status: "succeeded" })
    controller = createAiRun(service, "author", run.runId, "test")
    await expect(controller.refresh()).rejects.toBe(invalid)
    await controller.refresh()
    expect(controller.state.error).toBe(invalid)
  })
  it("a recovered snapshot does not restore the failure of an already consumed Resume", async () => {
    const service = api()
    const offline = new HttpRequestError("offline", undefined, "ERR_NETWORK", undefined)
    vi.mocked(service.resume).mockRejectedValueOnce(offline)
    vi.mocked(service.get).mockRejectedValueOnce(new HttpRequestError("busy", 503, "BUSY", undefined))
      .mockResolvedValueOnce({ ...run, status: "waitingForApproval", pendingInteraction: { interactionId: "next", type: "confirmation", payload: null } })
    controller = createAiRun(service, "author", run.runId, "test")
    await controller.mutate("resume", { interactionId: "old", decision: "approve" })
    expect(controller.state.error).toBe(offline)
    await controller.mutate("resume", { interactionId: "old", decision: "reject" })
    expect(controller.state.error).toMatchObject({ message: expect.stringContaining("上一操作结果尚未确认") })
    await expect(controller.refresh()).rejects.toMatchObject({ status: 503 })
    await controller.refresh()
    expect(controller.state.pendingOperation).toBeNull()
    expect(controller.state.error).toBeNull()
    expect(service.resume).toHaveBeenCalledOnce()
  })
  it.each(["cursor", "cancel"])("a recovered query restores the unresolved %s error", async (source) => {
    const service = api()
    controller = createAiRun(service, "author", run.runId, "test")
    const original = source === "cursor" ? new HttpRequestError("cursor", 409, "CONFLICT", undefined) : new HttpRequestError("cancel", undefined, "ERR_NETWORK", undefined)
    if (source === "cursor") {
      vi.mocked(service.events).mockRejectedValue(original)
      await controller.connect()
    } else {
      vi.mocked(service.cancel).mockRejectedValue(original)
      await controller.mutate("cancel")
    }
    const offline = new HttpRequestError("offline", undefined, "ERR_NETWORK", undefined)
    vi.mocked(service.get).mockRejectedValueOnce(offline)
    await expect(controller.refresh()).rejects.toBe(offline)
    expect(controller.state.error).toBe(offline)
    await controller.refresh()
    expect(controller.state.error).toBe(original)
    if (source === "cursor") expect(controller.state.connection).toContain("手动重连")
    else expect(controller.state.pendingOperation).toBe("cancel")
  })
  it("manual terminal snapshot stops an active subscription without cancelling the run", async () => {
    const service = api()
    controller = createAiRun(service, "author", run.runId, "test")
    const connection = controller.connect()
    await vi.advanceTimersByTimeAsync(0)
    vi.mocked(service.get).mockResolvedValueOnce({ ...run, status: "cancelled" })
    await controller.refresh()
    expect(vi.mocked(service.events).mock.calls[0]?.[2].aborted).toBe(true)
    await connection
    expect(controller.state.connection).toBe("任务已结束")
    expect(service.cancel).not.toHaveBeenCalled()
  })
  it("terminal recovery clears a temporary stream outage but retains the run failure", async () => {
    const service = api()
    const failure = { code: "model_error", message: "生成失败" }
    vi.mocked(service.events).mockRejectedValue(new HttpRequestError("busy", 503, "BUSY", undefined))
    vi.mocked(service.get).mockResolvedValueOnce(run).mockResolvedValueOnce({ ...run, status: "failed", failure })
    controller = createAiRun(service, "author", run.runId, "test")
    await controller.connect()
    expect(controller.state).toMatchObject({ run: { status: "failed", failure }, connection: "任务已结束", error: null })
  })
  it("keeps a cursor conflict visible when the snapshot reaches a terminal state", async () => {
    const service = api()
    const conflict = new HttpRequestError("cursor conflict", 409, "CONFLICT", undefined)
    vi.mocked(service.events).mockRejectedValue(conflict)
    controller = createAiRun(service, "author", run.runId, "test")
    await controller.connect()
    expect(controller.state.connection).toContain("手动重连")
    expect(controller.state.error).toBe(conflict)
    vi.mocked(service.get).mockResolvedValueOnce({ ...run, status: "succeeded" })
    await controller.refresh()
    expect(controller.state.connection).toBe("任务已结束")
    expect(controller.state.error).toBe(conflict)
  })
  it("429 waits and never automatically reconnects at expiry", async () => {
    const service = api()
    vi.mocked(service.events).mockRejectedValue(new HttpRequestError("busy", 429, "busy", undefined, undefined, 2))
    controller = createAiRun(service, "author", run.runId, "test")
    await controller.connect()
    await controller.connect()
    expect(service.events).toHaveBeenCalledOnce()
    expect(service.get).toHaveBeenCalledOnce()
    await vi.advanceTimersByTimeAsync(3000)
    expect(service.events).toHaveBeenCalledOnce()
  })
  it("uncertain resume persists key and exact body across refresh", async () => {
    const service = api()
    vi.mocked(service.resume).mockRejectedValue(new HttpRequestError("network", undefined, "NETWORK", undefined))
    controller = createAiRun(service, "author", run.runId, "test")
    const body = { interactionId: "text-stage", decision: "submit", payload: "original requirements" }
    await controller.mutate("resume", body)
    controller.stop()
    controller = createAiRun(service, "author", run.runId, "test")
    await controller.mutate("resume", body)
    const calls = vi.mocked(service.resume).mock.calls
    expect(calls[0]?.[2]).toBe(calls[1]?.[2])
    expect(calls[1]?.[1]).toEqual(body)
    await controller.mutate("resume", { ...body, payload: "different" })
    expect(service.resume).toHaveBeenCalledTimes(2)
  })
  it("400 permits corrected input with a new logical key", async () => {
    const service = api()
    vi.mocked(service.resume).mockRejectedValue(new HttpRequestError("invalid", 400, "INVALID", undefined))
    controller = createAiRun(service, "author", run.runId, "test")
    await controller.mutate("resume", { interactionId: "stage", decision: "submit", payload: "bad" })
    await controller.mutate("resume", { interactionId: "stage", decision: "submit", payload: "corrected" })
    const calls = vi.mocked(service.resume).mock.calls
    expect(calls[0]?.[2]).not.toBe(calls[1]?.[2])
  })
  it("late snapshot is ignored after local disposal", async () => {
    const service = api()
    let finish!: (value: AgentRun) => void
    vi.mocked(service.get).mockImplementation(() => new Promise((resolve) => { finish = resolve }))
    controller = createAiRun(service, "author", run.runId, "test")
    const connection = controller.connect()
    controller.stop()
    finish(run)
    await connection
    expect(controller.state.run).toBeNull()
    expect(service.events).not.toHaveBeenCalled()
  })
  it.each([0, 2])("snapshot 429 (%s seconds) stops notification queries and requires manual recovery", async (seconds) => {
    const service = api()
    let notify!: Parameters<AiApi["events"]>[4]
    vi.mocked(service.events).mockImplementation(async (_run, _auth, signal, _cursor, callback) => {
      notify = callback
      const { promise, resolve } = Promise.withResolvers<void>()
      signal.addEventListener("abort", () => resolve(), { once: true })
      await promise
    })
    vi.mocked(service.get).mockResolvedValueOnce(run).mockRejectedValueOnce(new HttpRequestError("limited", 429, "LIMITED", undefined, undefined, seconds)).mockResolvedValue(run)
    controller = createAiRun(service, "author", run.runId, "test")
    const connection = controller.connect()
    await vi.advanceTimersByTimeAsync(0)
    notify({ event: "message", data: JSON.stringify({ event_id: "first", run_id: run.runId, kind: "changed" }) })
    await vi.advanceTimersByTimeAsync(0)
    await connection
    expect(controller.state.waitUntil).toBe(Date.now() + seconds * 1000)
    notify({ event: "message", data: JSON.stringify({ event_id: "second", run_id: run.runId, kind: "changed" }) })
    if (seconds > 0) {
      await controller.refresh()
      await controller.connect()
      expect(service.get).toHaveBeenCalledTimes(2)
    }
    await vi.advanceTimersByTimeAsync(3000)
    expect(service.get).toHaveBeenCalledTimes(2)
    expect(service.events).toHaveBeenCalledOnce()
    await controller.refresh()
    expect(service.get).toHaveBeenCalledTimes(3)
    expect(service.events).toHaveBeenCalledOnce()
  })
  it("manual snapshot 429 prevents reads until its deadline, without scheduling recovery", async () => {
    const service = api()
    vi.mocked(service.get).mockRejectedValueOnce(new HttpRequestError("limited", 429, "LIMITED", undefined, undefined, 2)).mockResolvedValue(run)
    controller = createAiRun(service, "author", run.runId, "test")
    await expect(controller.refresh()).rejects.toMatchObject({ status: 429 })
    await controller.refresh()
    await controller.connect()
    expect(service.get).toHaveBeenCalledOnce()
    await vi.advanceTimersByTimeAsync(3000)
    expect(service.get).toHaveBeenCalledOnce()
    await controller.refresh()
    expect(service.get).toHaveBeenCalledTimes(2)
    expect(service.events).not.toHaveBeenCalled()
  })
  it.each([401, 403, 404].flatMap(status => (["author", "anonymous"] as const).map(auth => ({ status, auth }))))("$auth 订阅收到 $status 后清除旧快照，不再补查、重连或写入", async ({ status, auth }) => {
    const service = api()
    const denied = new HttpRequestError("denied", status, "DENIED", undefined)
    vi.mocked(service.events).mockRejectedValue(denied)
    controller = createAiRun(service, auth, run.runId, "test")
    controller.state.original = "旧原文"
    controller.state.interactionDrafts = { stage: "未提交" }
    await controller.connect()
    await vi.advanceTimersByTimeAsync(60000)
    await controller.refresh()
    await controller.connect(true)
    await controller.mutate("cancel")
    expect(controller.state).toMatchObject({ run: null, original: "", interactionDrafts: {}, activities: [], pendingOperation: null })
    expect(controller.state.error).toBe(denied)
    expect(service.get).toHaveBeenCalledExactlyOnceWith(run.runId, auth, expect.any(AbortSignal))
    expect(service.events).toHaveBeenCalledOnce()
    expect(vi.mocked(service.events).mock.calls[0]?.[1]).toBe(auth)
    expect(service.cancel).not.toHaveBeenCalled()
  })
  it.each([400, 409].flatMap((status) => [503, undefined].map((recoveryStatus) => ({ status, recoveryStatus }))))("original SSE $status cannot become retryable after recovery $recoveryStatus", async ({ status, recoveryStatus }) => {
    const service = api()
    vi.mocked(service.events).mockRejectedValue(new HttpRequestError("original", status, "ORIGINAL", undefined))
    vi.mocked(service.get).mockResolvedValueOnce(run).mockRejectedValue(new HttpRequestError("recovery", recoveryStatus, "BUSY", undefined))
    controller = createAiRun(service, "author", run.runId, "test")
    await controller.connect()
    await vi.advanceTimersByTimeAsync(60000)
    expect(service.get).toHaveBeenCalledTimes(2)
    expect(service.events).toHaveBeenCalledOnce()
    expect(vi.mocked(service.get).mock.calls.map(([, auth]) => auth)).toEqual(["author", "author"])
    expect(vi.mocked(service.events).mock.calls[0]?.[1]).toBe("author")
    expect(controller.state.connection).toContain("手动重连")
  })
  it("nonretryable SSE still accepts an authoritative terminal snapshot", async () => {
    const service = api()
    vi.mocked(service.events).mockRejectedValue(new HttpRequestError("invalid request", 400, "INVALID", undefined))
    vi.mocked(service.get).mockResolvedValueOnce(run).mockResolvedValueOnce({ ...run, status: "succeeded" })
    controller = createAiRun(service, "author", run.runId, "test")
    await controller.connect()
    expect(controller.state.run?.status).toBe("succeeded")
    expect(controller.state.connection).toBe("任务已结束")
  })
  it.each(["refresh", "conflict"])("late %s rejection cannot recreate cleared account storage", async (mode) => {
    const service = api()
    const { promise, reject } = Promise.withResolvers<AgentRun>()
    vi.mocked(service.get).mockReturnValue(promise)
    vi.mocked(service.resume).mockRejectedValue(new HttpRequestError("conflict", 409, "CONFLICT", undefined))
    controller = createAiRun(service, "author", run.runId, "test")
    const work = mode === "refresh" ? controller.refresh() : controller.mutate("resume", { interactionId: "old", decision: "approve" })
    await vi.advanceTimersByTimeAsync(0)
    controller.stop()
    storage.clear()
    const previousError = controller.state.error
    reject(new HttpRequestError("late failure", 503, "BUSY", undefined))
    await work
    expect(storage.size).toBe(0)
    expect(controller.state.error).toBe(previousError)
  })
  it.each(["new", "consumed", "terminal"])("authoritative %s snapshot clears expired resume without replaying it", async (stage) => {
    const service = api()
    const oldBody = { interactionId: "old", decision: "approve" }
    const oldKey = crypto.randomUUID()
    storage.set("test", JSON.stringify({ pending: { kind: "resume", key: oldKey, body: oldBody, createdAt: Date.now() - 25 * 60 * 60 * 1000 } }))
    vi.mocked(service.get).mockResolvedValue({ ...run, status: stage === "terminal" ? "succeeded" : "running", pendingInteraction: stage === "new" ? { interactionId: "new", type: "confirmation", payload: null } : null })
    vi.mocked(service.resume).mockRejectedValue(new HttpRequestError("uncertain", undefined, "NETWORK", undefined))
    vi.mocked(service.cancel).mockRejectedValue(new HttpRequestError("uncertain", undefined, "NETWORK", undefined))
    controller = createAiRun(service, "author", run.runId, "test")
    await controller.refresh()
    expect(controller.state.pendingOperation).toBeNull()
    await controller.retryPending()
    expect(service.resume).not.toHaveBeenCalled()
    if (stage === "new") {
      await controller.mutate("resume", { interactionId: "new", decision: "approve" })
      expect(service.resume).toHaveBeenCalledOnce()
      expect(vi.mocked(service.resume).mock.calls[0]?.[2]).not.toBe(oldKey)
    } else if (stage === "consumed") {
      await controller.mutate("cancel")
      expect(service.cancel).toHaveBeenCalledOnce()
    }
  })
  it("unchanged interaction retains an expired uncertain decision", async () => {
    const service = api()
    storage.set("test", JSON.stringify({ pending: { kind: "resume", key: crypto.randomUUID(), body: { interactionId: "old", decision: "approve" }, createdAt: Date.now() - 25 * 60 * 60 * 1000 } }))
    vi.mocked(service.get).mockResolvedValue({ ...run, pendingInteraction: { interactionId: "old", type: "confirmation", payload: null } })
    controller = createAiRun(service, "author", run.runId, "test")
    await controller.refresh()
    await controller.retryPending()
    await controller.mutate("cancel")
    expect(controller.state.pendingOperation).toBe("resume")
    expect(service.resume).not.toHaveBeenCalled()
    expect(service.cancel).not.toHaveBeenCalled()
  })
  it.each([false, true])("manual snapshot owns an abortable request after prior abort=%s", async (priorAbort) => {
    const service = api()
    controller = createAiRun(service, "author", run.runId, "test")
    if (priorAbort) {
      vi.mocked(service.get).mockRejectedValueOnce(new HttpRequestError("limited", 429, "LIMITED", undefined, undefined, 0))
      await expect(controller.refresh()).rejects.toMatchObject({ status: 429 })
    }
    const { promise, resolve } = Promise.withResolvers<AgentRun>()
    let requestSignal: AbortSignal | undefined
    vi.mocked(service.get).mockImplementation((_runId, _auth, signal) => { requestSignal = signal; return promise })
    const query = controller.refresh()
    await vi.advanceTimersByTimeAsync(0)
    expect(requestSignal).toBeDefined()
    expect(requestSignal?.aborted).toBe(false)
    controller.stop()
    expect(requestSignal?.aborted).toBe(true)
    resolve(run)
    expect(await query).toBeUndefined()
    expect(controller.state.run).toBeNull()
  })
})
