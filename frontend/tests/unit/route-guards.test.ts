import { createMemoryHistory, createRouter } from "vue-router"
import { setActivePinia } from "pinia"
import { createApp } from "vue"
import { afterEach, describe, expect, it } from "vitest"
import { authNavigationGuard } from "@/router/guards"
import { authorRoutes } from "@/router/modules/author"
import { authSessionKey } from "@/services/auth-session"
import { createFakeSession } from "../fixtures/fake-author"
import { authFixture } from "./auth-fixture"

afterEach(() => { setActivePinia(undefined) })

function guardedRouter(session?: ReturnType<typeof createFakeSession>) {
  const { store, controller } = authFixture()
  if (session) store.markAuthenticated(session)
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: "/", name: "home", component: {} },
      { path: "/login", name: "login", component: {} },
      ...authorRoutes,
    ],
  })
  // Node 项目不编译 .vue，保留真实匹配规则与 meta，只替换页面加载器。
  for (const route of router.getRoutes()) {
    if (route.components) route.components["default"] = {}
  }
  router.beforeEach(authNavigationGuard)
  createApp({}).provide(authSessionKey, controller).use(router)
  return router
}

describe("authentication navigation guard", () => {
  it.each(["/author", "/author/articles/42/edit"])("匿名访问 %s 保留原路径交给布局，不自动跳转登录", async (path) => {
    const router = guardedRouter()
    await router.push(path)
    expect(router.currentRoute.value.fullPath).toBe(path)
  })

  it.each(["/author/articles/new", "/author/articles/42/edit", "/author/taxonomy", "/author/ai", "/author/ai/runs/run"])("全权限允许 %s，但不跟随外站跳转参数", async (path) => {
    const router = guardedRouter({ ...createFakeSession(), allPermissions: true })
    await router.push({ path, query: { redirect: "//evil.example/path" } })
    expect(router.currentRoute.value.path).toBe(path)
    expect(router.currentRoute.value.query["redirect"]).toBe("//evil.example/path")
    const denied = guardedRouter(createFakeSession())
    await denied.push({ path, query: { redirect: "//evil.example/path" } })
    expect(denied.currentRoute.value.fullPath).toBe("/")
  })

  it.each<[string[], string, string]>([
    [[], "/author", "/"],
    [["article.create"], "/author", "/author/articles/new"],
    [["taxonomy.manage"], "/author", "/author/taxonomy"],
    [["article.read", "article.create"], "/author", "/author/articles"],
    [["article.create"], "/author/articles", "/"],
    [["article.read"], "/author/articles/42", "/author/articles/42"],
    [["article.read"], "/author/articles/new", "/"],
    [["article.read"], "/author/articles/42/edit", "/"],
    [["article.edit"], "/author/articles/42/edit", "/"],
    [["article.read", "article.edit"], "/author/articles/42/edit", "/author/articles/42/edit"],
    [["article.read"], "/author/ai", "/"],
    [["ai.use"], "/author/ai/runs/run", "/"],
    [["ai.use", "article.read"], "/author/ai/runs/run", "/author/ai/runs/run"],
  ])("%j 访问 %s 应到达 %s", async (permissions, path, expected) => {
    const router = guardedRouter(createFakeSession(undefined, permissions))
    await router.push(path)
    expect(router.currentRoute.value.fullPath).toBe(expected)
  })
})
