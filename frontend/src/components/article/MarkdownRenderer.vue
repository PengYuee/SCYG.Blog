<script setup lang="ts">
import { computed, inject, useId } from "vue"
import { MdCatalog, MdPreview, type HeadList, type MdHeadingId } from "md-editor-v3"
import "md-editor-v3/lib/preview.css"
import { sanitizeMarkdown } from "@/security/sanitize-markdown"
import { authorSuspendedKey } from "@/services/auth-session"
import { currentTheme } from "@/theme/theme"

/** Markdown 阅读器输入属性。 */
type Props = {
  /** 来自文章接口或未来编辑器的未受信任 Markdown。 */
  readonly markdown: string
  /** 详情阅读模式，由页面管理独立目录。 */ readonly reading?: boolean
  /** 仅省略与页面标题相同的开头一级标题，不改变存储内容。 */ readonly documentTitle?: string
}

const props = withDefaults(defineProps<Props>(), { reading: false })
// 内置缩放会把图片复制到 body，脱离作者布局的会话遮蔽范围。
const authorLayout = inject(authorSuspendedKey, null) !== null
const emit = defineEmits<{ catalog: [editorId: string, visible: boolean, headingId: MdHeadingId] }>()

/** 当前组件实例独有的预览与目录 DOM 标识。 */
const previewId = `article-markdown-${useId()}`
const readingHeadingId: MdHeadingId = ({ index }) => `${previewId}-heading-${index}`
function reportCatalog(headings: HeadList[]): void {
  if (props.reading) emit("catalog", previewId, headings.length > 0, readingHeadingId)
}

/** 目录与预览共同消费的安全 Markdown 源，阻止原始 HTML 标题绕过安全边界。 */
const sanitizedMarkdown = computed(
  /**
   * 清理当前 Markdown 源。
   * @returns 可交给 md-editor-v3 解析和提取目录的安全源。
   */
  () => {
    let source = props.markdown
    if (props.reading && props.documentTitle !== undefined) {
      // 只跨过空行和简单独立图片，不跨过介绍文字、复杂链接或代码块。
      const prefix = /^(?:\uFEFF)?(?:(?:[ \t]*\r?\n)|(?: {0,3}!\[[^\]\r\n]*\]\([^()\r\n]*\)[ \t]*\r?\n))*/.exec(source)?.[0] ?? ""
      const leadingTitle = /^ {0,3}#[ \t]+(.+?)(?:[ \t]+#+)?[ \t]*(?:\r?\n|$)/.exec(source.slice(prefix.length))
      if (leadingTitle !== null && leadingTitle[1]?.trim() === props.documentTitle.trim()) {
        const remainder = source.slice(prefix.length + leadingTitle[0].length)
        source = prefix + (/^\r?\n/.test(remainder) ? remainder : `\n${remainder}`)
      }
    }
    return sanitizeMarkdown(source)
  },
)
</script>

<template>
  <div data-testid="markdown-layout" class="blog-markdown grid gap-8 lg:grid-cols-[minmax(0,var(--layout-reading-measure))_16rem] lg:justify-center" :class="{ 'reading-markdown': reading }">
    <div class="min-w-0">
      <slot name="header" />
      <div :role="reading ? 'region' : undefined" :aria-label="reading ? '文章正文' : undefined">
      <MdPreview
      :id="previewId"
      :model-value="sanitizedMarkdown"
      :no-img-zoom-in="authorLayout"
      :sanitize="sanitizeMarkdown"
      language="zh-CN"
      preview-theme="github"
      v-bind="reading ? { theme: currentTheme === 'night' ? 'dark' : 'light', mdHeadingId: readingHeadingId } : {}"
      @on-get-catalog="reportCatalog"
      />
      </div>
      <slot name="footer" />
    </div>
    <aside v-if="!reading" class="border-l border-border-subtle pl-6 lg:sticky lg:top-[calc(var(--layout-nav-height)+var(--space-6))] lg:self-start" aria-label="文章目录">
      <MdCatalog :editor-id="previewId" scroll-element="html" />
    </aside>
  </div>
</template>
