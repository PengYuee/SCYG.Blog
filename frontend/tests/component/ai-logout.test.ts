import { flushPromises, mount } from "@vue/test-utils"
import { createPinia } from "pinia"
import { afterEach, expect, it, vi } from "vitest"
import { createMemoryHistory, createRouter, RouterView } from "vue-router"
import { Permission } from "@/generated/permissions"
import { apiServicesKey, createApiServices } from "@/request/api-services"
import type { AgentRun } from "@/request/generated"
import { HttpRequestError } from "@/request/http-error"
import { authorRoutes } from "@/router/modules/author"
import { clearAuthorAiState } from "@/services/ai-session-state"
import { authSessionKey, createAuthSessionController } from "@/services/auth-session"
import { useAuthStore } from "@/stores/auth"
import { createFakeSession } from "../fixtures/fake-author"

const running: AgentRun = {
  runId: "writing", capability: "write", status: "running", recipeId: "writing-v1", recipeVersion: "v1",
  createdAt: "2026-10-10T00:00:00Z", updatedAt: "2026-10-10T00:00:00Z",
  streamUrl: "/api/v1/runs/writing/events", result: null, failure: null, pendingInteraction: null,
}

afterEach(() => {
  clearAuthorAiState()
  vi.restoreAllMocks()
})

async function openAuthorAi(path: string, initial = running) {
  const pinia = createPinia()
  const services = createApiServices({ get: vi.fn(), post: vi.fn(), patch: vi.fn(), delete: vi.fn() }, "https://blog.test")
  const auth = createAuthSessionController(services.auth, useAuthStore(pinia), vi.fn())
  const me = vi.spyOn(services.auth, "me").mockResolvedValue(createFakeSession(undefined, [Permission.ArticleRead, Permission.AiUse]))
  // 只观察是否发出退出请求，不跳转 IAM。
  const logout = vi.spyOn(services.auth, "logout").mockReturnValue(Promise.withResolvers<never>().promise)
  await auth.restore()
  const ai = services.ai
  const get = vi.spyOn(ai, "get").mockResolvedValueOnce(initial).mockResolvedValue(running)
  const events = vi.spyOn(ai, "events").mockImplementation(async (_run, _auth, signal, _cursor, _emit, ready) => {
    ready?.()
    await new Promise<void>(resolve => signal.addEventListener("abort", () => resolve(), { once: true }))
  })
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [...authorRoutes, { path: "/", name: "home", component: { template: "<p>首页</p>" } }],
  })
  await router.push(path)
  const wrapper = mount(RouterView, {
    global: { plugins: [pinia, router], provide: { [authSessionKey]: auth, [apiServicesKey]: services } },
  })
  await flushPromises()
  async function click(label: string) {
    const button = wrapper.findAll("button").find(item => item.text() === label)
    if (!button) throw new Error(`缺少按钮：${label}`)
    await button.trigger("click")
    await flushPromises()
  }
  return { wrapper, router, ai, get, events, logout, click, auth, me }
}

it("未知创建重试被拒后同人恢复，只有手动重试才用原键提交", async () => {
  const { wrapper, ai, auth, me } = await openAuthorAi("/author/ai")
  const create = vi.spyOn(ai, "create")
    .mockRejectedValueOnce(new HttpRequestError("结果不明", undefined, "NETWORK", undefined))
    .mockRejectedValueOnce(new HttpRequestError("身份待复核", 403, "FORBIDDEN", undefined))
    .mockRejectedValueOnce(new HttpRequestError("结果不明", undefined, "NETWORK", undefined))
  await wrapper.get("textarea").setValue("上次可能已经接纳")
  async function submit() {
    await wrapper.get("form").trigger("submit")
    await flushPromises()
  }
  await submit()
  await submit()
  me.mockRejectedValueOnce(new HttpRequestError("暂不可用", 503, "UNAVAILABLE", undefined))
  await auth.restore("passive")
  await flushPromises()
  await auth.restore()
  await flushPromises()
  expect(create).toHaveBeenCalledTimes(2)
  expect(wrapper.text()).toContain("重试原创建操作")
  await submit()
  expect(create).toHaveBeenCalledTimes(3)
  expect(create.mock.calls[2]?.slice(0, 3)).toEqual(create.mock.calls[0]?.slice(0, 3))
})

it("重试原创建操作时再次拦截退出，换号后旧响应不再影响新页", async () => {
  const { wrapper, ai, logout, click, me, auth, router } = await openAuthorAi("/author/ai")
  const retry = Promise.withResolvers<AgentRun>()
  const create = vi.spyOn(ai, "create")
    .mockRejectedValueOnce(new HttpRequestError("结果不明", undefined, "NETWORK", undefined))
    .mockReturnValueOnce(retry.promise)
  await wrapper.get("textarea").setValue("原账号问题")
  await wrapper.get("form").trigger("submit")
  await flushPromises()
  expect(wrapper.text()).toContain("重试原创建操作")
  await wrapper.get("form").trigger("submit")
  expect(create).toHaveBeenCalledTimes(2)
  expect(create.mock.calls[1]?.[2]).toBe(create.mock.calls[0]?.[2])
  await click("退出登录")
  expect(logout).not.toHaveBeenCalled()

  me.mockResolvedValueOnce(createFakeSession("b".repeat(32), [Permission.ArticleRead, Permission.AiUse]))
  await auth.restore("passive")
  await flushPromises()
  expect(create.mock.calls[1]?.[4]?.aborted).toBe(true)
  retry.resolve(running)
  await flushPromises()
  expect(router.currentRoute.value.path).toBe("/author/ai")
  expect(wrapper.get("textarea").element.value).toBe("")
  await click("退出登录")
  expect(logout).toHaveBeenCalledOnce()
})

it("作者创建请求在途时不能退出，取得任务地址后不必等待页面跳转", async () => {
  const { wrapper, router, ai, logout, click } = await openAuthorAi("/author/ai")
  const response = Promise.withResolvers<AgentRun>()
  const create = vi.spyOn(ai, "create").mockReturnValue(response.promise)
  const navigation = Promise.withResolvers<boolean>()
  const entering = vi.fn(() => navigation.promise)
  router.beforeEach(entering)
  await wrapper.get("textarea").setValue("检索开发指南")
  await wrapper.get("form").trigger("submit")
  expect(create).toHaveBeenCalledOnce()
  await click("退出登录")
  expect(logout).not.toHaveBeenCalled()

  response.resolve({ ...running, capability: "search", recipeId: "search-v1" })
  await flushPromises()
  expect(entering).toHaveBeenCalledOnce()
  expect(wrapper.get('a[href="/author/ai/runs/writing"]').text()).toBe("打开当前任务")
  await click("退出登录")
  expect(logout).toHaveBeenCalledOnce()
  navigation.resolve(false)
})

it("作者回应在途时不能退出，回应成功后重新订阅事件期间可以退出", async () => {
  const { wrapper, ai, events, logout, click } = await openAuthorAi("/author/ai/runs/writing", {
    ...running, status: "waitingForApproval",
    pendingInteraction: {
      interactionId: "requirements", type: "textInput",
      payload: { title: "补充要求", prompt: "请说明读者", min_length: 1, max_length: 16000 },
    },
  })
  const response = Promise.withResolvers<AgentRun>()
  const resume = vi.spyOn(ai, "resume").mockReturnValue(response.promise)
  await wrapper.get("textarea").setValue("面向初学者")
  await wrapper.get("form").trigger("submit")
  expect(resume).toHaveBeenCalledOnce()
  await click("退出登录")
  expect(logout).not.toHaveBeenCalled()

  response.resolve(running)
  await flushPromises()
  expect(events).toHaveBeenCalledTimes(2)
  expect(wrapper.text()).toContain("已连接")
  await click("退出登录")
  expect(logout).toHaveBeenCalledOnce()
  expect(events.mock.calls[1]?.[2].aborted).toBe(true)
})

it("作者取消在途时不能退出，冲突后补查状态期间可以退出", async () => {
  const { ai, get, logout, click } = await openAuthorAi("/author/ai/runs/writing")
  vi.spyOn(window, "confirm").mockReturnValue(true)
  const response = Promise.withResolvers<AgentRun>()
  const cancel = vi.spyOn(ai, "cancel").mockReturnValue(response.promise)
  await click("取消任务")
  expect(cancel).toHaveBeenCalledOnce()
  await click("退出登录")
  expect(logout).not.toHaveBeenCalled()

  const snapshot = Promise.withResolvers<AgentRun>()
  get.mockReturnValueOnce(snapshot.promise)
  response.reject(new HttpRequestError("任务状态冲突", 409, "CONFLICT", undefined))
  await flushPromises()
  expect(get).toHaveBeenCalledTimes(2)
  await click("退出登录")
  expect(logout).toHaveBeenCalledOnce()
  snapshot.resolve(running)
})
