// @vitest-environment jsdom
import { START_LOCATION } from "vue-router"
import { describe, expect, it, vi } from "vitest"
import { createBlogScrollBehavior } from "@/router/scroll-behavior"

function restorationStub(eligible = false) {
  return { arm: vi.fn(() => eligible), cancel: vi.fn(), wait: vi.fn(async () => false as const) }
}

describe("router scroll priority", () => {
  it("keeps the viewport stable when homepage search mode or filters change", async () => {
    // Given: 用户已经滚动到首页结果区。
    const restoration = restorationStub()
    const behavior = createBlogScrollBehavior(restoration)
    // When: 切换首页搜索模式，只更新查询参数。
    const result = await behavior({ ...START_LOCATION, fullPath: "/?mode=ai", name: "home" }, { ...START_LOCATION, fullPath: "/", name: "home" }, null)
    // Then: 不把用户带回整屏首屏。
    expect(result).toBe(false)
  })
  it("prioritizes an eligible initial reload over a non-null history saved position", async () => {
    const restoration = restorationStub(true)
    const behavior = createBlogScrollBehavior(restoration)
    expect(await behavior({ ...START_LOCATION, fullPath: "/articles", name: "article-list" }, START_LOCATION, { left: 0, top: 88 })).toBe(false)
    expect(restoration.arm).toHaveBeenCalledWith("/articles")
    expect(restoration.wait).toHaveBeenCalledOnce()
  })

  it("keeps saved position first for ordinary back and forward navigation", async () => {
    const restoration = restorationStub()
    const behavior = createBlogScrollBehavior(restoration)
    expect(await behavior({ ...START_LOCATION, fullPath: "/", name: "home" }, { ...START_LOCATION, fullPath: "/articles/1" }, { left: 0, top: 420 })).toEqual({ left: 0, top: 420 })
    expect(restoration.cancel).toHaveBeenCalledOnce()
    expect(restoration.arm).not.toHaveBeenCalled()
  })

  it("cancels pending reload restoration on every later navigation before hash or top", async () => {
    const restoration = restorationStub()
    const behavior = createBlogScrollBehavior(restoration)
    expect(await behavior({ ...START_LOCATION, hash: "#content", fullPath: "/next#content" }, { ...START_LOCATION }, null)).toEqual({ el: "#content" })
    expect(await behavior({ ...START_LOCATION, fullPath: "/next" }, { ...START_LOCATION }, null)).toEqual({ top: 0 })
    expect(restoration.cancel).toHaveBeenCalledTimes(2)
  })

  it("uses the target's scroll margin for routed hashes without changing history priority", async () => {
    const target = document.createElement("main")
    target.id = "blog-content"
    target.style.scrollMarginTop = "72px"
    document.body.append(target)
    try {
      const restoration = restorationStub()
      const behavior = createBlogScrollBehavior(restoration)
      const route = { ...START_LOCATION, hash: "#blog-content", fullPath: "/#blog-content", name: "home" }
      expect(await behavior(route, START_LOCATION, null)).toEqual({ el: "#blog-content", top: 72 })
      expect(await behavior(route, { ...START_LOCATION, fullPath: "/articles" }, { left: 0, top: 420 })).toEqual({ left: 0, top: 420 })
    } finally {
      target.remove()
    }
  })

  it.each([
    ["admin-unavailable", "/admin"],
    ["public-not-found", "/missing"],
    ["login", "/login"],
    ["author-article-new", "/author/articles/new"],
    ["legacy-article-invalid", "/article/nope"],
  ])("does not arm initial route %s because it has no ready signal", async (name, fullPath) => {
    const restoration = restorationStub(true)
    const behavior = createBlogScrollBehavior(restoration)
    expect(await behavior({ ...START_LOCATION, fullPath, name }, START_LOCATION, null)).toEqual({ top: 0 })
    expect(restoration.arm).not.toHaveBeenCalled()
  })
})
