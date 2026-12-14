import { createPinia } from "pinia"
import { flushPromises, mount } from "@vue/test-utils"
import { createMemoryHistory, createRouter } from "vue-router"
import { beforeAll, expect, it, vi } from "vitest"
import { HttpRequestError } from "@/request/http-error"
import type { AuthorTag } from "@/services/author-contracts"
import TaxonomyView from "@/views/author/TaxonomyView.vue"
import { createFakeAuthorRuntime } from "../fixtures/fake-author"

beforeAll(() => {
  window.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  }
})

async function openDictionary(runtime: ReturnType<typeof createFakeAuthorRuntime>) {
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: "/", component: TaxonomyView }] })
  await router.push("/")
  const wrapper = mount(TaxonomyView, {
    props: { runtime }, global: { plugins: [router, createPinia()] }, attachTo: document.body,
  })
  await flushPromises()
  return wrapper
}

function button(id: string) {
  const element = document.querySelector(`[data-testid="${id}"]`)
  if (!(element instanceof HTMLButtonElement)) throw new Error(`缺少按钮 ${id}`)
  return element
}

it("重试字典后忽略第一次加载的迟到标签", async () => {
  const runtime = createFakeAuthorRuntime()
  const stale = Promise.withResolvers<readonly AuthorTag[]>()
  vi.spyOn(runtime.taxonomy, "listArticleTypes").mockRejectedValueOnce(new Error("离线"))
  const tags = vi.spyOn(runtime.taxonomy, "listTags").mockReturnValueOnce(stale.promise)
  const wrapper = await openDictionary(runtime)
  try {
    expect(tags.mock.calls[0]?.[1]?.aborted).toBe(true)
    await wrapper.get('[data-testid="retry-taxonomy-init"]').trigger("click")
    await flushPromises()
    stale.resolve([])
    await flushPromises()
    expect(wrapper.text()).toContain("Vue")
  } finally {
    wrapper.unmount()
  }
})

it("标签读取失败立即中止同组的分类请求", async () => {
  const runtime = createFakeAuthorRuntime()
  const delayed = Promise.withResolvers<never>()
  const categories = vi.spyOn(runtime.taxonomy, "listArticleTypes").mockReturnValueOnce(delayed.promise)
  vi.spyOn(runtime.taxonomy, "listTags").mockRejectedValueOnce(new Error("离线"))
  const wrapper = await openDictionary(runtime)
  try {
    expect(categories.mock.calls[0]?.[1]?.aborted).toBe(true)
  } finally {
    wrapper.unmount()
    delayed.reject(new Error("取消"))
  }
})

it("离开字典页面会取消两项仍在等待的读取", async () => {
  const runtime = createFakeAuthorRuntime()
  const delayed = Promise.withResolvers<readonly []>()
  const categories = vi.spyOn(runtime.taxonomy, "listArticleTypes").mockReturnValueOnce(delayed.promise)
  const tags = vi.spyOn(runtime.taxonomy, "listTags").mockReturnValueOnce(delayed.promise)
  const wrapper = await openDictionary(runtime)
  const signals = [categories.mock.calls[0]?.[1], tags.mock.calls[0]?.[1]]
  expect(signals.map(signal => signal?.aborted)).toEqual([false, false])
  wrapper.unmount()
  expect(signals.map(signal => signal?.aborted)).toEqual([true, true])
  delayed.resolve([])
  await flushPromises()
})

it("创建结果未知且读取失败时显示提交名称，不编造资源编号", async () => {
  const runtime = createFakeAuthorRuntime()
  vi.spyOn(runtime.taxonomy, "createTag").mockRejectedValueOnce(new HttpRequestError("超时", undefined, "TIMEOUT", null))
  vi.spyOn(runtime.taxonomy, "listTags").mockResolvedValueOnce([]).mockRejectedValueOnce(new Error("离线"))
  const wrapper = await openDictionary(runtime)
  try {
    await wrapper.get('[data-testid="create-tag"]').trigger("click")
    await flushPromises()
    const input = document.querySelector('[data-testid="tag-name"]')
    if (!(input instanceof HTMLInputElement)) throw new Error("找不到标签输入框")
    input.value = "  接口设计  "
    input.dispatchEvent(new Event("input", { bubbles: true }))
    await flushPromises()
    button("submit-create-tag").click()
    await flushPromises()
    const alert = wrapper.get('[data-testid="taxonomy-read-error"]').text()
    expect(alert).toContain("标签“接口设计”")
    expect(alert).not.toContain("#")
  } finally {
    wrapper.unmount()
  }
})

it("删除冲突刷新失败后只补读，重新打开目标并确认后才发送新版本", async () => {
  const runtime = createFakeAuthorRuntime()
  const stale = { id: 1, version: 1, name: "旧名称" }
  const latest = { ...stale, version: 2, name: "新名称" }
  const remove = vi.spyOn(runtime.taxonomy, "deleteTag")
    .mockRejectedValueOnce(new HttpRequestError("版本变化", 412, "STALE", null))
    .mockResolvedValueOnce(undefined)
  vi.spyOn(runtime.taxonomy, "listTags").mockResolvedValueOnce([stale])
    .mockRejectedValueOnce(new Error("离线")).mockResolvedValueOnce([latest]).mockResolvedValueOnce([])
  const wrapper = await openDictionary(runtime)
  try {
    await wrapper.get('[aria-label="删除标签“旧名称”"]').trigger("click")
    await flushPromises()
    const previous = button("confirm-delete-tag")
    previous.click()
    await flushPromises()
    const alert = wrapper.get('[data-testid="taxonomy-read-error"]')
    expect(alert.text()).toContain("标签“旧名称”")
    expect(alert.text()).toContain("#1")
    expect(alert.text()).not.toContain("取消选择")
    await alert.get("button").trigger("click")
    await flushPromises()
    previous.click()
    expect(remove).toHaveBeenCalledTimes(1)
    await wrapper.get('[aria-label="删除标签“新名称”"]').trigger("click")
    await flushPromises()
    button("confirm-delete-tag").click()
    await flushPromises()
    expect(remove).toHaveBeenLastCalledWith({ id: 1, version: 2 })
    expect(wrapper.text()).not.toContain("新名称")
  } finally {
    wrapper.unmount()
  }
})

it("输入法选词不提交，去空白后接受 60 个 Unicode 字符并保留刷新顺序和较新版本", async () => {
  const runtime = createFakeAuthorRuntime()
  const name = "𠮷".repeat(60)
  const created = { id: 3, name, version: 1 }
  const latest = { ...created, name: "最新名称", version: 2 }
  const create = vi.spyOn(runtime.taxonomy, "createTag").mockResolvedValue(created)
  const old = { id: 1, version: 1, name: "旧条目" }
  vi.spyOn(runtime.taxonomy, "listTags").mockResolvedValueOnce([old]).mockResolvedValueOnce([latest, old])
  const wrapper = await openDictionary(runtime)
  try {
    await wrapper.get('[data-testid="create-tag"]').trigger("click")
    await flushPromises()
    const input = document.querySelector('[data-testid="tag-name"]')
    if (!(input instanceof HTMLInputElement)) throw new Error("找不到标签输入框")
    input.value = "前缀"
    input.dispatchEvent(new Event("input", { bubbles: true }))
    input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", isComposing: true, bubbles: true }))
    await flushPromises()
    expect(create).not.toHaveBeenCalled()
    input.value = `A\u0085B`
    input.dispatchEvent(new Event("input", { bubbles: true }))
    await flushPromises()
    expect(button("submit-create-tag").disabled).toBe(true)
    input.value = ` ${name}\u0085`
    input.dispatchEvent(new Event("input", { bubbles: true }))
    await flushPromises()
    button("submit-create-tag").click()
    await flushPromises()
    expect(create).toHaveBeenCalledWith(name)
    expect(wrapper.findAll("ul").at(-1)?.text()).toMatch(/最新名称.*旧条目/)
  } finally {
    wrapper.unmount()
  }
})
