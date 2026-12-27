import { setActivePinia } from "pinia"
import { afterEach, describe, expect, it, vi } from "vitest"
import type { AuthSession } from "@/request/generated"
import { SessionSuspendedError } from "@/request/auth-policy"
import { HttpRequestError } from "@/request/http-error"
import { authorTabSubject, clearAuthorAiState, onAuthorSessionChange } from "@/services/ai-session-state"
import { authFixture, blogSession } from "./auth-fixture"

afterEach(() => {
  clearAuthorAiState()
  setActivePinia(undefined)
  vi.unstubAllGlobals()
})

function failure(status: number) {
  return new HttpRequestError("无法确认会话", status, "HTTP_ERROR", undefined)
}

describe("authentication session", () => {
  it("刷新后重新确认本站会话，资料降级不影响登录", async () => {
    const first = authFixture()
    await first.controller.restore()
    expect(first.store.state).toEqual({ kind: "authenticated", session: blogSession() })

    const { controller, me, store } = authFixture()
    const pending = Promise.withResolvers<AuthSession>()
    me.mockReturnValueOnce(pending.promise)
    const restoring = controller.restore()
    expect(store.state.kind).toBe("restoring")
    expect(() => controller.captureAuthor()).toThrow(SessionSuspendedError)
    const session = blogSession(undefined, ["article.read", "ai.use"])
    session.user.nickname = "用户"
    session.user.avatarUrl = ""
    pending.resolve(session)
    await restoring
    expect(controller.currentState()).toEqual({ kind: "authenticated", session })
    expect(authorTabSubject()).toBe(session.user.id)
  })

  it.each([[401, "anonymous"], [403, "denied"]] as const)("回查返回 %i 时进入 %s，结束旧作者订阅", async (status, kind) => {
    const { controller, me, notify } = authFixture()
    me.mockResolvedValueOnce(blogSession(undefined, ["article.read", "ai.use"]))
    await controller.restore()
    expect(authorTabSubject()).toBe(blogSession().user.id)
    const stop = vi.fn()
    const unsubscribe = onAuthorSessionChange(stop)
    try {
      me.mockRejectedValueOnce(failure(status))
      await controller.restore("passive")
      expect(controller.currentState()).toEqual({ kind })
      expect(stop).toHaveBeenCalledOnce()
      expect(() => authorTabSubject()).toThrow()
      expect(notify).toHaveBeenCalledOnce()
    } finally {
      unsubscribe()
    }
  })

  it.each(["article.read", "ai.use"])("同人复核仅剩 %s 时保留登录，结束作者任务", async remaining => {
    const { controller, me } = authFixture()
    const author = blogSession(undefined, ["article.read", "ai.use"])
    me.mockResolvedValueOnce(author)
    await controller.restore()
    const stop = vi.fn()
    const unsubscribe = onAuthorSessionChange(stop)
    try {
      me.mockRejectedValueOnce(failure(503))
      await controller.restore("passive")
      expect(controller.suspended.value).toBe(true)
      expect(stop).not.toHaveBeenCalled()
      const reduced = blogSession(author.user.id, [remaining])
      me.mockResolvedValueOnce(reduced)
      await controller.restore()
      expect(controller.currentState()).toEqual({ kind: "authenticated", session: reduced })
      expect(controller.suspended.value).toBe(false)
      expect(stop).toHaveBeenCalledOnce()
      expect(() => authorTabSubject()).toThrow()
    } finally {
      unsubscribe()
    }
  })

  it("服务暂不可用时不判为退出，手动重试在查询之前通知其他页", async () => {
    const { controller, me, notify } = authFixture()
    me.mockRejectedValueOnce(failure(503))
    await controller.restore()
    expect(controller.currentState()).toEqual({ kind: "unavailable" })
    expect(() => controller.captureAuthor()).toThrow(SessionSuspendedError)
    expect(notify).toHaveBeenCalledBefore(me)

    notify.mockClear()
    me.mockClear()
    await controller.restore()
    expect(notify).toHaveBeenCalledBefore(me)
    expect(controller.currentState()).toEqual({ kind: "authenticated", session: blogSession() })
  })

  it.each(["success", "401"])("被动回查完成后忽略迟到的旧会话结果 %s", async (result) => {
    const { controller, me, notify } = authFixture()
    const old = Promise.withResolvers<AuthSession>()
    const current = blogSession("b".repeat(32), ["article.read", "ai.use"])
    me.mockReturnValueOnce(old.promise).mockResolvedValueOnce(current)
    const first = controller.restore()
    await controller.restore("passive")
    if (result === "success") old.resolve(blogSession())
    else old.reject(failure(401))
    await first
    expect(controller.currentState()).toEqual({ kind: "authenticated", session: current })
    expect(authorTabSubject()).toBe(current.user.id)
    expect(notify).toHaveBeenCalledOnce()
  })

  it("同一代的多个作者请求返回 401 只过期一次，不发起退出写请求", async () => {
    const { controller, notify, logout, me } = authFixture()
    me.mockResolvedValueOnce(blogSession(undefined, ["article.read", "ai.use"]))
    await controller.restore()
    notify.mockClear()
    const first = controller.captureAuthor().onUnauthorized
    const second = controller.captureAuthor().onUnauthorized
    first()
    second()
    expect(controller.currentState()).toEqual({ kind: "expired", reason: "登录会话已过期，请重新登录" })
    expect(() => authorTabSubject()).toThrow()
    expect(notify).toHaveBeenCalledOnce()
    await controller.logout()
    expect(logout).not.toHaveBeenCalled()
  })

  it("退出期间不重复提交或被动恢复，清理旧身份后继续 IAM 退出", async () => {
    const { controller, me, logout, notify } = authFixture()
    const replace = vi.fn()
    vi.stubGlobal("window", { location: { replace } })
    me.mockResolvedValueOnce(blogSession(undefined, ["article.read", "ai.use"]))
    await controller.restore()
    const stale = controller.captureAuthor().onUnauthorized
    notify.mockClear()
    const pending = Promise.withResolvers<{ logoutUrl: string }>()
    logout.mockReturnValueOnce(pending.promise)
    const leaving = controller.logout()
    stale()
    await controller.logout()
    await controller.restore("passive")
    expect(logout).toHaveBeenCalledOnce()
    expect(me).toHaveBeenCalledOnce()
    expect(notify).not.toHaveBeenCalled()
    expect(replace).not.toHaveBeenCalled()
    expect(() => controller.captureAuthor()).toThrow(HttpRequestError)

    pending.resolve({ logoutUrl: "https://iam.test/logout" })
    await leaving
    expect(controller.currentState()).toEqual({ kind: "anonymous" })
    expect(() => authorTabSubject()).toThrow()
    expect(notify).toHaveBeenCalledOnce()
    expect(notify).toHaveBeenCalledBefore(replace)
    expect(replace).toHaveBeenCalledExactlyOnceWith("https://iam.test/logout")
  })

  it("未取得退出地址时只回查本站会话，不重发退出或宣称全局成功", async () => {
    const { controller, me, logout } = authFixture()
    me.mockResolvedValueOnce(blogSession(undefined, ["article.read", "ai.use"]))
    await controller.restore()
    const unavailable = failure(503)
    logout.mockRejectedValueOnce(unavailable)
    me.mockRejectedValueOnce(failure(401))
    await expect(controller.logout()).rejects.toBe(unavailable)
    expect(logout).toHaveBeenCalledOnce()
    expect(me).toHaveBeenCalledTimes(2)
    expect(controller.currentState()).toEqual({ kind: "anonymous" })
    expect(() => authorTabSubject()).toThrow()
  })
})
