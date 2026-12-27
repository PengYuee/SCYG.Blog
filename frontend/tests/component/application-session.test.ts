import { flushPromises } from "@vue/test-utils"
import { AxiosHeaders, type AxiosAdapter } from "axios"
import { setActivePinia } from "pinia"
import { expect, it, vi } from "vitest"
import { mountApplication } from "@/application"
import { http } from "@/request/http"
import { router } from "@/router"
import { clearAuthorAiState } from "@/services/ai-session-state"
import { createFakeSession } from "../fixtures/fake-author"

// 保留应用装配和真实导航组件，只隔离历史栈与文章请求。
vi.mock("@/router", async () => {
  const { createMemoryHistory, createRouter } = await import("vue-router")
  const { default: BlogNavigation } = await import("@/components/public/BlogNavigation.vue")
  return { router: createRouter({ history: createMemoryHistory(), routes: [{ path: "/", component: BlogNavigation }] }) }
})

it("启动时丢弃旧令牌，不等待 me 才展示公共导航；跨页通知只触发回查", async () => {
  const root = document.createElement("div")
  root.id = "app"
  document.body.append(root)
  const key = "scyg.auth.session"
  const stored = new Map([[key, JSON.stringify({ accessToken: "legacy", tokenType: "Bearer", expiresAt: "2099-01-01T00:00:00Z" })]])
  vi.stubGlobal("localStorage", {
    getItem: (name: string) => stored.get(name) ?? null,
    setItem: (name: string, value: string) => stored.set(name, value),
    removeItem: (name: string) => stored.delete(name),
  })
  const postMessage = vi.fn()
  const Channel = vi.fn(class {
    onmessage?: () => void
    postMessage = postMessage
  })
  vi.stubGlobal("BroadcastChannel", Channel)
  const installed = vi.spyOn(router, "install")
  const events = vi.spyOn(window, "addEventListener")
  const documentEvents = vi.spyOn(document, "addEventListener")
  const pending = Promise.withResolvers<void>()
  const previous = http.defaults.adapter
  let session = createFakeSession()
  const me = vi.fn<AxiosAdapter>(async config => {
    await pending.promise
    return { config, status: 200, statusText: "OK", headers: new AxiosHeaders(), data: session }
  })
  http.defaults.adapter = me
  try {
    mountApplication({ serverUrl: window.location.origin })
    await router.isReady()
    await flushPromises()
    expect(localStorage.getItem(key)).toBeNull()
    expect(root.querySelector("nav")?.textContent).toContain("主页")
    expect(root.querySelector('[role="status"]')?.textContent).toBe("确认登录中…")
    expect(postMessage).toHaveBeenCalledExactlyOnceWith("refresh")
    expect(me).toHaveBeenCalledOnce()
    expect(me.mock.calls[0]?.[0].url).toBe("/api/v1/auth/me")
    expect(me.mock.calls[0]?.[0].headers.get("Authorization")).toBeUndefined()
    pending.resolve()
    await flushPromises()
    expect(root.textContent).toContain("林溪")
    expect(localStorage.getItem(key)).toBeNull()

    session = createFakeSession("b".repeat(32))
    session.user.nickname = "江月"
    Channel.mock.instances[0]?.onmessage?.()
    await flushPromises()
    expect(me).toHaveBeenCalledTimes(2)
    expect(root.textContent).toContain("江月")
    expect(root.textContent).not.toContain("林溪")
    expect(postMessage).toHaveBeenCalledOnce()

    // 旧账号的复核在途，新账号回调后未广播；可见性恢复必须使旧响应失效。
    const stale = Promise.withResolvers<void>()
    const oldUser = session
    me.mockImplementationOnce(async config => {
      await stale.promise
      return { config, status: 200, statusText: "OK", headers: new AxiosHeaders(), data: oldUser }
    })
    Channel.mock.instances[0]?.onmessage?.()
    await flushPromises()
    session = createFakeSession()
    vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible")
    document.dispatchEvent(new Event("visibilitychange"))
    await flushPromises()
    expect(root.textContent).toContain("林溪")
    stale.resolve()
    await flushPromises()
    expect(root.textContent).not.toContain("江月")
    expect(root.textContent).toContain("林溪")

    session = oldUser
    window.dispatchEvent(new Event("focus"))
    await flushPromises()
    expect(root.textContent).toContain("江月")
    expect(postMessage).toHaveBeenCalledOnce()
  } finally {
    installed.mock.calls[0]?.[0].unmount()
    for (const [type, listener, options] of events.mock.calls) {
      if (type === "pageshow" || type === "pagehide" || type === "focus") window.removeEventListener(type, listener, options)
    }
    for (const [type, listener, options] of documentEvents.mock.calls) {
      if (type === "visibilitychange") document.removeEventListener(type, listener, options)
    }
    if (previous === undefined) delete http.defaults.adapter
    else http.defaults.adapter = previous
    clearAuthorAiState()
    setActivePinia(undefined)
    localStorage.removeItem(key)
    root.remove()
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  }
})
