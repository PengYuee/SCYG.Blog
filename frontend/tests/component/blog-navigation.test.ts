import { mount, type VueWrapper } from "@vue/test-utils"
import { createPinia } from "pinia"
import { createMemoryHistory, createRouter } from "vue-router"
import { describe, expect, it, vi } from "vitest"
import BlogNavigation from "@/components/public/BlogNavigation.vue"
import { Permission } from "@/generated/permissions"
import { authorRoutes } from "@/router/modules/author"
import type { AuthSession } from "@/request/generated"
import { authSessionKey, type AuthSessionController } from "@/services/auth-session"
import { createFakeSession } from "../fixtures/fake-author"

const routes = ["/", "/articles", "/articles/:id", "/login"].map((path) => ({ path, component: { template: "<div />" } }))

async function mountNavigation(session: AuthSession | null, path = "/", homeAction?: () => void): Promise<VueWrapper> {
  const router = createRouter({ history: createMemoryHistory(), routes: [...routes, ...authorRoutes] })
  await router.push(path)
  await router.isReady()
  const authSession: Pick<AuthSessionController, "currentState"> = {
    currentState: () => session ? { kind: "authenticated", session } : { kind: "anonymous" },
  }
  return mount(BlogNavigation, {
    props: homeAction === undefined ? {} : { homeAction },
    global: { plugins: [router, createPinia()], provide: { [authSessionKey]: authSession } },
  })
}

describe("BlogNavigation authentication entry", () => {

  it("全权限会话显示个人设置和退出，写作台优先进入文章管理", async () => {
    const wrapper = await mountNavigation({ ...createFakeSession(), allPermissions: true })
    const settings = wrapper.get('a[href="https://iam.test/settings"]')
    expect(settings.text()).toContain("林溪")
    expect(settings.get("img").attributes("src")).toBe("https://iam.test/avatar.png")
    await settings.get("img").trigger("error")
    expect(settings.find("img").exists()).toBe(false)
    expect(settings.find("svg").exists()).toBe(true)
    expect(wrapper.get("button").text()).toBe("退出登录")
    expect(wrapper.get('a[href="/author/articles"]').text()).toBe("写作台")
    expect(wrapper.find('a[href^="/admin"]').exists()).toBe(false)
    expect(wrapper.findAll("a")).toHaveLength(3)
    expect(wrapper.get('a[href="/"]').text()).toBe("主页")
    expect(wrapper.find('a[href="/login"], a[href^="/api/v1/auth/login"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it.each([
    { permissions: [Permission.ArticleRead, Permission.ArticleCreate], path: "/author/articles" },
    { permissions: [Permission.ArticleCreate, Permission.TaxonomyManage], path: "/author/articles/new" },
    { permissions: [Permission.TaxonomyManage], path: "/author/taxonomy" },
  ])("写作台按可访问页面进入 $path", async ({ permissions, path }) => {
    const wrapper = await mountNavigation({ ...createFakeSession(), permissions })
    expect(wrapper.get('a[href^="/author"]').attributes("href")).toBe(path)
  })

  it("shows login instead of authoring for an anonymous session", async () => {
    const wrapper = await mountNavigation(null)
    expect(wrapper.get('a[href="/api/v1/auth/login?returnTo=%2F"]').text()).toBe("登录")
    expect(wrapper.find('a[href="/author/articles/new"]').exists()).toBe(false)
    expect(wrapper.findAll("a")).toHaveLength(2)
    expect(wrapper.get('a[href="/"]').text()).toBe("主页")
    wrapper.unmount()
  })

  it("uses a homepage button to invoke the supplied Hero action without changing the route", async () => {
    const homeAction = vi.fn()
    const wrapper = await mountNavigation(null, "/?mode=ai&runId=retained-run", homeAction)
    const home = wrapper.findAll("button").find((button) => button.text() === "主页")
    expect(home).toBeDefined()
    expect(home!.element.tagName).toBe("BUTTON")
    expect(home!.attributes("type")).toBe("button")
    expect(home!.attributes("href")).toBeUndefined()
    expect(wrapper.find('a[href="/"]').exists()).toBe(false)
    await home!.trigger("click")
    expect(homeAction).toHaveBeenCalledOnce()
    expect(wrapper.vm.$route.fullPath).toBe("/?mode=ai&runId=retained-run")
    expect(wrapper.get('a[href="/api/v1/auth/login?returnTo=%2F%3Fmode%3Dai%26runId%3Dretained-run"]').text()).toBe("登录")
    wrapper.unmount()
  })

  it("does not expose the homepage action on an article route", async () => {
    const wrapper = await mountNavigation(createFakeSession(), "/articles/42")
    expect(wrapper.findAll("button").some((button) => button.text() === "主页")).toBe(false)
    expect(wrapper.get('a[href="/"]').text()).toBe("主页")
    expect(wrapper.get('a[href="https://iam.test/settings"]').text()).toContain("个人设置")
    expect(wrapper.find('a[href^="/author"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it.each([
    ["/articles/42#intro", "%2Farticles%2F42%23intro"],
    ["/login?redirect=//evil.example/path", "%2F"],
  ])("从 %s 登录只返回允许的本站页面", async (path, target) => {
    const wrapper = await mountNavigation(null, path)
    expect(wrapper.get(`a[href="/api/v1/auth/login?returnTo=${target}"]`).text()).toBe("登录")
  })
})
