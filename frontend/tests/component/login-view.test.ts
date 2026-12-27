import { mount } from "@vue/test-utils"
import { createMemoryHistory, createRouter } from "vue-router"
import { describe, expect, it } from "vitest"
import { authSessionKey, type AuthSessionController } from "@/services/auth-session"
import type { AuthState } from "@/stores/auth"
import LoginView from "@/views/public/LoginView.vue"
import { createFakeSession } from "../fixtures/fake-author"

async function mountLogin(path = "/login", state: AuthState = { kind: "anonymous" }) {
  const controller: Pick<AuthSessionController, "currentState"> = { currentState: () => state }
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: "/login", component: LoginView },
      { path: "/", component: { template: "<div />" } },
    ],
  })
  await router.push(path)
  await router.isReady()
  return mount(LoginView, {
    global: {
      plugins: [router],
      provide: { [authSessionKey]: controller },
      stubs: { PublicLayout: { template: "<main><slot /></main>" } },
    },
  })
}

describe("LoginView", () => {
  it("通过本站入口前往 IAM 并返回首页，不在 Blog 收集密码", async () => {
    const wrapper = await mountLogin()
    expect(wrapper.get('a[href="/api/v1/auth/login?returnTo=%2F"]').text()).toBe("前往 IAM 登录")
    expect(wrapper.get('a[href="/"]').text()).toBe("返回首页")
    expect(wrapper.find("form, input").exists()).toBe(false)
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
  })

  it.each([
    ["error=denied", "该账号未获准访问博客。"],
    ["error=invalid", "登录请求无效或已过期，请重新登录。"],
    ["error=exchange", "本次登录未完成，请重新发起登录。"],
    ["error=unavailable", "登录服务暂不可用。"],
    ["redirect=/author/articles/new", "登录参数无效。"],
    ["error=denied&error=invalid", "登录参数无效。"],
  ])("登录回跳 %s 显示对应错误，重试不携带失败参数", async (query, message) => {
    const wrapper = await mountLogin(`/login?${query}`)
    expect(wrapper.get('[role="alert"]').text()).toBe(message)
    expect(wrapper.get('a[href="/api/v1/auth/login?returnTo=%2F"]').text()).toBe("前往 IAM 登录")
    expect(wrapper.find("form, input").exists()).toBe(false)
  })

  it("确认会话期间和已登录后均不重复发起登录", async () => {
    const restoring = await mountLogin("/login", { kind: "restoring" })
    expect(restoring.get('[role="status"]').text()).toBe("正在确认登录状态…")
    expect(restoring.find('a[href^="/api/v1/auth/login"]').exists()).toBe(false)
    const signedIn = await mountLogin("/login", { kind: "authenticated", session: createFakeSession() })
    expect(signedIn.text()).toContain("当前已登录。")
    expect(signedIn.find('a[href^="/api/v1/auth/login"]').exists()).toBe(false)
  })

  it("并行登录已成功时，另一次换码失败不要求再次登录", async () => {
    const wrapper = await mountLogin("/login?error=exchange", { kind: "authenticated", session: createFakeSession() })
    expect(wrapper.get('[role="alert"]').text()).toBe("本次登录未完成，原会话仍有效。")
    expect(wrapper.find('a[href^="/api/v1/auth/login"]').exists()).toBe(false)
  })
})
