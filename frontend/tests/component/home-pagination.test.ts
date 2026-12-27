import { flushPromises, mount } from "@vue/test-utils"
import { createMemoryHistory, createRouter, RouterView } from "vue-router"
import { expect, it, vi } from "vitest"
import { apiServicesKey, createApiServices } from "@/request/api-services"
import type { Article } from "@/request/generated"
import type { HttpTransport } from "@/request/transport"
import { publicRoutes } from "@/router/modules/public"
import { scrollRestorationKey } from "@/services/scroll-restoration"

it("从旧列表地址进入首页，保留筛选，滚动不翻页，第二页失败后只重试该页", async () => {
  const requests: unknown[] = []
  const get: HttpTransport["get"] = async (url, config) => {
    if (!url.endsWith("/articles")) {
      return { data: { items: [], page: { number: 1, size: 100, totalItems: 0, totalPages: 0 } } }
    }
    requests.push(config)
    if (requests.length === 2) throw new Error("第二页暂不可用")
    const page = requests.length === 1 ? 1 : 2
    const items = Array.from({ length: page === 1 ? 9 : 1 }, (_, index): Article => {
      const id = (page - 1) * 9 + index + 1
      return {
        id, title: `Vue 文章 ${id}`, slug: `vue-${id}`, digest: "摘要", content: "正文",
        author: { nickname: "原作者", avatarUrl: "" },
        articleTypeId: 2, articleType: { id: 2, name: "前端", image: null }, tagIds: [9],
        status: 2, support: 1, comment: 1, visited: id, version: 1,
        createdAt: "2026-07-11T00:00:00Z", updatedAt: null,
      }
    })
    return { data: { items, page: { number: page, size: 9, totalItems: 10, totalPages: 2 } } }
  }
  const services = createApiServices({ get, post: vi.fn(), patch: vi.fn(), delete: vi.fn() }, "http://localhost:5000")
  const markReady = vi.fn()
  const router = createRouter({ history: createMemoryHistory(), routes: publicRoutes })
  await router.push("/articles?q=Vue&articleTypeId=2&tagId=9")
  const wrapper = mount(RouterView, {
    global: {
      plugins: [router],
      provide: { [apiServicesKey]: services, [scrollRestorationKey]: { markReady } },
      stubs: { BlogLayout: { template: "<main><slot /></main>" } },
    },
  })
  try {
    await flushPromises()
    expect(router.currentRoute.value.name).toBe("home")
    window.dispatchEvent(new Event("scroll"))
    await flushPromises()
    const params = { pageSize: 9, articleTypeId: 2, tagId: 9, q: "Vue" }
    expect(requests).toMatchObject([{ params: { ...params, page: 1 } }])
    const grid = wrapper.get('[data-testid="article-grid"]')
    expect(grid.findAll("article")).toHaveLength(9)
    await wrapper.get('[data-testid="load-more"]').trigger("click")
    await flushPromises()
    expect(grid.findAll("article")).toHaveLength(9)
    expect(wrapper.get('[data-testid="feed-error"]').text()).toContain("第二页暂不可用")
    await wrapper.get('[data-testid="feed-retry"]').trigger("click")
    await flushPromises()
    expect(requests.slice(1)).toMatchObject([2, 2].map(page => ({ params: { ...params, page } })))
    expect(grid.findAll("article")).toHaveLength(10)
    expect(grid.text()).toContain("Vue 文章 10")
    expect(wrapper.find('[data-testid="feed-error"]').exists()).toBe(false)
    expect(markReady).toHaveBeenCalledOnce()
  } finally {
    wrapper.unmount()
  }
})
