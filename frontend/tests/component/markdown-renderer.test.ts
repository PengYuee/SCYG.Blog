import { mount } from "@vue/test-utils"
import { defineComponent, h } from "vue"
import { describe, expect, it, vi } from "vitest"
import MarkdownRenderer from "@/components/article/MarkdownRenderer.vue"
import { sanitizeMarkdown } from "@/security/sanitize-markdown"

const MdPreviewStub = defineComponent({
  name: "MdPreview",
  emits: ["onGetCatalog"],
  inheritAttrs: false,
  props: { id: { type: String, required: true }, modelValue: { type: String, required: true }, sanitize: { type: Function, required: true }, mdHeadingId: Function },
  setup(props) {
    return () => h("article", { "data-preview-id": props.id, innerHTML: sanitizeMarkdown('<h1 id="safe-heading">Safe heading</h1><pre><code>code</code></pre><table><tbody><tr><td>cell</td></tr></tbody></table><img src="/images/safe.png" alt="safe">') })
  },
})

const MdCatalogStub = defineComponent({
  name: "MdCatalog",
  inheritAttrs: false,
  props: { editorId: { type: String, required: true } },
  setup(props) { return () => h("nav", { "data-catalog-for": props.editorId }, "Safe heading") },

})

describe("MarkdownRenderer", () => {
  it.each([
    ["# Same title\n\nBody", "\nBody"],
    ["![cover](/cover.jpg)\n# Same title\n\nBody", "![cover](/cover.jpg)\n\nBody"],
    ["# Another heading\n\nBody", "# Another heading\n\nBody"],
    ["```md\n# Same title\n```\n", "```md\n# Same title\n```\n"],
    ["![cover](/cover.jpg) Introduction (note)\n# Same title\n\nBody", "![cover](/cover.jpg) Introduction (note)\n# Same title\n\nBody"],
    ["![cover](/cover.jpg)\nIntroduction (note)\n# Same title\n\nBody", "![cover](/cover.jpg)\nIntroduction (note)\n# Same title\n\nBody"],
    ["![cover](/cover.jpg)\n# Same title\n---\n\nBody", "![cover](/cover.jpg)\n\n---\n\nBody"],
  ])("omits only a matching opening document title in reading mode: %s", (markdown, expected) => {
    const wrapper = mount(MarkdownRenderer, { props: { markdown, reading: true, documentTitle: "Same title" }, global: { stubs: { MdPreview: MdPreviewStub, MdCatalog: MdCatalogStub } } })
    expect(wrapper.findComponent(MdPreviewStub).props("modelValue")).toBe(sanitizeMarkdown(expected))
  })

  it("reports reading catalog ownership to the page without rendering a nested sidebar", async () => {
    const wrapper = mount(MarkdownRenderer, { props: { markdown: "Body", reading: true }, global: { stubs: { MdPreview: MdPreviewStub, MdCatalog: MdCatalogStub } } })
    expect(wrapper.find('[aria-label="文章目录"]').exists()).toBe(false)
    wrapper.findComponent(MdPreviewStub).vm.$emit("onGetCatalog", [{ text: "Section", level: 2, line: 0 }])
    await wrapper.vm.$nextTick()
    const id = wrapper.findComponent(MdPreviewStub).props("id")
    const headingId = wrapper.findComponent(MdPreviewStub).props("mdHeadingId")
    if (headingId === undefined) throw new Error("Missing reading heading resolver")
    expect(wrapper.emitted("catalog")?.at(-1)).toEqual([id, true, headingId])
    expect(headingId({ text: "Section with punctuation!", level: 2, index: 2 })).toBe(`${id}-heading-2`)
    expect(wrapper.find('[aria-label="文章目录"]').exists()).toBe(false)
    wrapper.findComponent(MdPreviewStub).vm.$emit("onGetCatalog", [])
    await wrapper.vm.$nextTick()
    expect(wrapper.emitted("catalog")?.at(-1)).toEqual([id, false, headingId])
    expect(wrapper.find('[aria-label="文章目录"]').exists()).toBe(false)
  })

  it("connects sanitized source, preview hook, and catalog to one stable preview", () => {
    // Given: Markdown containing a malicious raw-HTML heading.
    const markdown = '# Safe heading\n<h2 onclick="alert(1)">Injected</h2>'
    // When: the article renderer mounts.
    const wrapper = mount(MarkdownRenderer, { props: { markdown }, global: { stubs: { MdPreview: MdPreviewStub, MdCatalog: MdCatalogStub } } })
    // Then: preview and catalog share an ID and only sanitized source enters md-editor.
    const preview = wrapper.findComponent(MdPreviewStub)
    expect(preview.props("modelValue")).toBe(sanitizeMarkdown(markdown))
    expect(preview.props("sanitize")).toBe(sanitizeMarkdown)
    expect(wrapper.get("nav").attributes("data-catalog-for")).toBe(wrapper.get("article").attributes("data-preview-id"))
    expect(preview.props("modelValue")).not.toContain("onclick")
  })

  it("renders heading, code, table, safe image, and catalog artifacts", () => {
    // Given / When: safe feature Markdown is rendered through the bounded component harness.
    const wrapper = mount(MarkdownRenderer, { props: { markdown: "# Safe heading" }, global: { stubs: { MdPreview: MdPreviewStub, MdCatalog: MdCatalogStub } } })
    // Then: named reader-visible artifacts exist.
    expect(wrapper.get("h1").text()).toBe("Safe heading")
    expect(wrapper.get("code").text()).toBe("code")
    expect(wrapper.get("table").text()).toBe("cell")
    expect(wrapper.get("img").attributes("src")).toBe("/images/safe.png")
    expect(wrapper.get("nav").text()).toBe("Safe heading")
  })

  it("uses an isolated preview and catalog ID for every renderer instance", () => {
    // Given: two renderers owned by one Vue application.
    const Harness = defineComponent({ setup: () => () => h("div", [h(MarkdownRenderer, { markdown: "# First" }), h(MarkdownRenderer, { markdown: "# Second" })]) })
    // When: both renderer instances mount together.
    const wrapper = mount(Harness, { global: { stubs: { MdPreview: MdPreviewStub, MdCatalog: MdCatalogStub } } })
    const previews = wrapper.findAll("article")
    // Then: each catalog binds to a distinct preview ID.
    expect(previews[0]?.attributes("data-preview-id")).not.toBe(previews[1]?.attributes("data-preview-id"))
    expect(wrapper.findAll("nav")[0]?.attributes("data-catalog-for")).toBe(previews[0]?.attributes("data-preview-id"))
  })
})
